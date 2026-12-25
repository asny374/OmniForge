package devicelog

import (
	"bufio"
	"context"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
)

// ADBOptions configures the dual-channel read-only ADB connection (pure-Go TCP or official adb.exe CLI).
type ADBOptions struct {
	Backend    string           `json:"backend"`    // BackendTCP | BackendCLI
	ServerAddr string           `json:"serverAddr"` // defaults to 127.0.0.1:5037 for BackendTCP
	ADBPath    string           `json:"adbPath"`    // defaults to "adb" for BackendCLI
	Runner     *executil.Runner `json:"-"`
}

// DevicePackageInfo describes one installed Android package read via strictly read-only `pm list packages -f`.
type DevicePackageInfo struct {
	PackageName string `json:"packageName"`
	APKPath     string `json:"apkPath"`
	IsSystem    bool   `json:"isSystem"`
}

const (
	// Strictly read-only package listing commands (NEVER pm uninstall / disable / clear).
	cmdListSystemPackages = "pm list packages -f -s"
	cmdListUserPackages   = "pm list packages -f -3"
)

// ParsePackageListOutput parses standard Android `pm list packages -f` lines:
// `package:/system/priv-app/Foo/Foo.apk=com.example.foo`
// It splits on the LAST `=` so Android 11–15 `/data/app/~~base64==/...` paths containing `=` parse accurately.
func ParsePackageListOutput(raw string, isSystem bool) []DevicePackageInfo {
	var out []DevicePackageInfo
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 32<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || !strings.HasPrefix(line, "package:") {
			continue
		}
		rest := strings.TrimPrefix(line, "package:")
		sep := strings.LastIndex(rest, "=")
		if sep <= 0 || sep >= len(rest)-1 {
			continue
		}
		apkPath := strings.TrimSpace(rest[:sep])
		pkgName := strings.TrimSpace(rest[sep+1:])
		if apkPath == "" || pkgName == "" {
			continue
		}
		out = append(out, DevicePackageInfo{
			PackageName: pkgName,
			APKPath:     apkPath,
			IsSystem:    isSystem,
		})
	}
	return out
}

// ListInstalledPackagesReadOnly queries a connected ADB device for all installed system and third-party
// packages using strictly read-only `pm list packages -f -s` and `pm list packages -f -3` over the
// configured dual-channel ADB transport (TCP smart-socket or official adb.exe CLI).
func ListInstalledPackagesReadOnly(ctx context.Context, opts ADBOptions, serial string) ([]DevicePackageInfo, error) {
	client := &Client{
		Backend:    opts.Backend,
		ServerAddr: opts.ServerAddr,
		ADBPath:    opts.ADBPath,
		Runner:     opts.Runner,
	}
	return client.ListInstalledPackagesReadOnly(ctx, serial)
}

// ListInstalledPackagesReadOnly executes strictly read-only `pm list packages -f -s` and
// `pm list packages -f -3` via the Client's dual-channel read-only shell.
func (c *Client) ListInstalledPackagesReadOnly(ctx context.Context, serial string) ([]DevicePackageInfo, error) {
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "请先选择已连接的设备序列号。", "")
	}

	sysRaw, err := c.readOnlyShell(ctx, serial, cmdListSystemPackages)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeADBNotConnected, "无法读取设备系统应用列表（请检查 USB 调试授权状态）。", serial, err)
	}
	usrRaw, err := c.readOnlyShell(ctx, serial, cmdListUserPackages)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeADBNotConnected, "无法读取设备第三方应用列表（请检查 USB 调试授权状态）。", serial, err)
	}

	byPkg := make(map[string]DevicePackageInfo, 256)
	for _, item := range ParsePackageListOutput(usrRaw, false) {
		byPkg[item.PackageName] = item
	}
	// System packages take precedence if a system app also appears as updated.
	for _, item := range ParsePackageListOutput(sysRaw, true) {
		byPkg[item.PackageName] = item
	}

	result := make([]DevicePackageInfo, 0, len(byPkg))
	for _, item := range byPkg {
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b DevicePackageInfo) int {
		return strings.Compare(a.PackageName, b.PackageName)
	})
	return result, nil
}
