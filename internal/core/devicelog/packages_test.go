package devicelog

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
)

func TestParsePackageListOutputMIUIAndAndroid14EdgeCases(t *testing.T) {
	raw := strings.Join([]string{
		"package:/system/priv-app/SystemUI/SystemUI.apk=com.android.systemui",
		"package:/product/priv-app/MSA/MSA.apk=com.miui.msa.global",
		"package:/system_ext/priv-app/SecurityCenter/SecurityCenter.apk=com.miui.securitycenter",
		"package:/vendor/app/VendorService/VendorService.apk=com.vendor.service",
		"package:/mi_ext/product/app/MiBrowser/MiBrowser.apk=com.miui.browser",
		"package:/apex/com.android.art/javalib/art.apk=com.android.art",
		// Android 11-15 randomized /data/app path containing multiple '=' characters in base64 dir names!
		"package:/data/app/~~aBcDeFgH123456==/com.example.chat-XyZ987==/base.apk=com.example.chat\r",
		"   ",
		"WARNING: ignoring malformed line without prefix",
		"package:malformed_no_equals",
		"package:=empty_path",
		"package:/system/app/EmptyPkg/EmptyPkg.apk=",
	}, "\n")

	parsed := ParsePackageListOutput(raw, true)
	if len(parsed) != 7 {
		t.Fatalf("expected 7 parsed packages, got %d: %+v", len(parsed), parsed)
	}

	byPkg := make(map[string]DevicePackageInfo, len(parsed))
	for _, p := range parsed {
		byPkg[p.PackageName] = p
		if !p.IsSystem {
			t.Errorf("expected IsSystem=true for %s", p.PackageName)
		}
	}

	if got := byPkg["com.example.chat"].APKPath; got != "/data/app/~~aBcDeFgH123456==/com.example.chat-XyZ987==/base.apk" {
		t.Fatalf("LastIndex '=' parsing failed for Android 14 /data/app path: got %q", got)
	}
	if got := byPkg["com.miui.msa.global"].APKPath; got != "/product/priv-app/MSA/MSA.apk" {
		t.Fatalf("unexpected MSA path: %q", got)
	}
	if got := byPkg["com.android.art"].APKPath; got != "/apex/com.android.art/javalib/art.apk" {
		t.Fatalf("unexpected APEX path: %q", got)
	}
	if got := byPkg["com.miui.browser"].APKPath; got != "/mi_ext/product/app/MiBrowser/MiBrowser.apk" {
		t.Fatalf("unexpected mi_ext path: %q", got)
	}
}

func TestListInstalledPackagesReadOnlyMockTCPServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var mu sync.Mutex
	var executedShellCmds []string

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				for {
					cmd, err := readMockCmd(c)
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(cmd, "host:transport:"):
						_, _ = io.WriteString(c, "OKAY")
					case cmd == "shell:"+cmdListSystemPackages:
						mu.Lock()
						executedShellCmds = append(executedShellCmds, cmd)
						mu.Unlock()
						_, _ = io.WriteString(c, "OKAY")
						_, _ = io.WriteString(c, strings.Join([]string{
							"package:/system/priv-app/SystemUI/SystemUI.apk=com.android.systemui",
							"package:/product/priv-app/MSA/MSA.apk=com.miui.msa.global",
							"package:/data/app/~~upd==/com.google.android.gms-1==/base.apk=com.google.android.gms",
						}, "\n")+"\n")
						return
					case cmd == "shell:"+cmdListUserPackages:
						mu.Lock()
						executedShellCmds = append(executedShellCmds, cmd)
						mu.Unlock()
						_, _ = io.WriteString(c, "OKAY")
						_, _ = io.WriteString(c, strings.Join([]string{
							"package:/data/app/~~usr1==/com.tencent.mm-ab==/base.apk=com.tencent.mm",
							"package:/data/app/~~usr2==/org.mozilla.firefox-cd==/base.apk=org.mozilla.firefox",
						}, "\n")+"\n")
						return
					default:
						msg := "forbidden or unexpected command: " + cmd
						_, _ = io.WriteString(c, fmt.Sprintf("FAIL%04x%s", len(msg), msg))
						return
					}
				}
			}(conn)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Empty serial must fail cleanly before dialing.
	if _, err := ListInstalledPackagesReadOnly(ctx, ADBOptions{Backend: BackendTCP, ServerAddr: ln.Addr().String()}, "   "); err == nil ||
		apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath for empty serial, got %v", err)
	}

	pkgs, err := ListInstalledPackagesReadOnly(ctx, ADBOptions{
		Backend:    BackendTCP,
		ServerAddr: ln.Addr().String(),
	}, "HYPEROS_SER_01")
	if err != nil {
		t.Fatalf("ListInstalledPackagesReadOnly failed: %v", err)
	}
	if len(pkgs) != 5 {
		t.Fatalf("expected 5 merged packages, got %d: %+v", len(pkgs), pkgs)
	}

	byPkg := make(map[string]DevicePackageInfo, len(pkgs))
	for _, p := range pkgs {
		byPkg[p.PackageName] = p
	}
	if !byPkg["com.miui.msa.global"].IsSystem || byPkg["com.miui.msa.global"].APKPath != "/product/priv-app/MSA/MSA.apk" {
		t.Fatalf("unexpected system package entry: %+v", byPkg["com.miui.msa.global"])
	}
	if byPkg["com.tencent.mm"].IsSystem || byPkg["com.tencent.mm"].APKPath != "/data/app/~~usr1==/com.tencent.mm-ab==/base.apk" {
		t.Fatalf("unexpected user package entry: %+v", byPkg["com.tencent.mm"])
	}

	// Verify strictly read-only commands were executed and nothing else.
	mu.Lock()
	cmds := append([]string(nil), executedShellCmds...)
	mu.Unlock()
	if len(cmds) != 2 {
		t.Fatalf("expected exactly 2 read-only shell commands, got %v", cmds)
	}
	for _, cmd := range cmds {
		low := strings.ToLower(cmd)
		if strings.Contains(low, "uninstall") || strings.Contains(low, "disable") || strings.Contains(low, "clear") {
			t.Fatalf("forbidden mutating command executed: %s", cmd)
		}
	}
}
