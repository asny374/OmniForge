// Package toolset embeds version-locked external binaries (Spec Section 0 & Section 10)
// and self-extracts them on demand into a runtime working directory with strict SHA-256 verification.
//
// Full support for runtime working directories containing Chinese characters and spaces.
package toolset

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
)

//go:embed assets/erofs-tools-v1.9.4-cygwin64.zip
var erofsToolsZip []byte

// ErofsToolsVersion is the locked release identifier of the embedded erofs-tools suite.
const ErofsToolsVersion = "erofs-tools-v1.9.4-gf36cadb5-261112"

// BinarySpec defines a locked embedded binary or support DLL and its expected SHA-256 digest.
type BinarySpec struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Role   string `json:"role"`
}

// LockedErofsSpecs lists every file in erofs-tools-v1.9.4-cygwin64.zip with locked SHA-256 digests.
var LockedErofsSpecs = []BinarySpec{
	{
		Name:   "cygwin1.dll",
		SHA256: "d66788fce4ef1ce787fc1a83f2dd1e063e58bbf0d48ad93164ee195a983c035e",
		Role:   "Cygwin POSIX 运行时动态库",
	},
	{
		Name:   "mkfs.erofs.exe",
		SHA256: "8aebbe23c7fdf7d446f3bcd5d361a6f44e6b494a657ed2fb43908e90b8c877d3",
		Role:   "EROFS 镜像打包工具（Cygwin 目录模式 / --tar=f 流输入模式）",
	},
	{
		Name:   "fsck.erofs.exe",
		SHA256: "42246917d422b58f55ba4f98c43dad1b6682c57f390133d4829066a2e11c0b05",
		Role:   "EROFS 文件系统结构完整性校验工具",
	},
	{
		Name:   "extract.erofs.exe",
		SHA256: "18b88825e869d9cdc38c19299e9eb25a5b854c600f11a0d761440915a11bc76d",
		Role:   "EROFS 目录树与 fs_config / file_contexts 上下文提取工具",
	},
	{
		Name:   "dump.erofs.exe",
		SHA256: "31abc61ed997bfd84563abe7eb59f4b1f2e991d0177212c6a40dca54a4bb06b2",
		Role:   "EROFS 超级块与元数据统计诊断工具",
	},
}

// ErofsPaths holds verified absolute paths to the extracted erofs-tools executables.
type ErofsPaths struct {
	Version    string `json:"version"`
	Dir        string `json:"dir"`
	MkfsExe    string `json:"mkfsExe"`
	FsckExe    string `json:"fsckExe"`
	ExtractExe string `json:"extractExe"`
	DumpExe    string `json:"dumpExe"`
	CygwinDLL  string `json:"cygwinDll"`
}

// ToolStatusItem reports the live verification status of an embedded tool for the GUI/diagnostics.
type ToolStatusItem struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Role      string `json:"role"`
	Path      string `json:"path"`
	Expected  string `json:"expectedSha256"`
	Actual    string `json:"actualSha256"`
	Extracted bool   `json:"extracted"`
	Verified  bool   `json:"verified"`
}

// Manager coordinates thread-safe self-extraction and SHA-256 integrity checks for embedded tools.
type Manager struct {
	mu     sync.Mutex
	logger *applog.Logger
}

// NewManager constructs a toolset Manager.
func NewManager(logger *applog.Logger) *Manager {
	return &Manager{logger: logger}
}

// DefaultEnv returns standard UTF-8 locale variables required by Cygwin binaries when handling
// paths or filenames containing Chinese characters and spaces on Windows.
func DefaultEnv() []string {
	return []string{
		"LC_ALL=C.UTF-8",
		"LANG=C.UTF-8",
	}
}

// EnsureErofsTools verifies or extracts the locked erofs-tools suite under workRoot.
func (m *Manager) EnsureErofsTools(workRoot string) (ErofsPaths, error) {
	targetDir, err := m.ensureSuite(workRoot, ErofsToolsVersion, erofsToolsZip, LockedErofsSpecs)
	if err != nil {
		return ErofsPaths{}, err
	}
	return ErofsPaths{
		Version:    ErofsToolsVersion,
		Dir:        targetDir,
		MkfsExe:    filepath.Join(targetDir, "mkfs.erofs.exe"),
		FsckExe:    filepath.Join(targetDir, "fsck.erofs.exe"),
		ExtractExe: filepath.Join(targetDir, "extract.erofs.exe"),
		DumpExe:    filepath.Join(targetDir, "dump.erofs.exe"),
		CygwinDLL:  filepath.Join(targetDir, "cygwin1.dll"),
	}, nil
}

func (m *Manager) ensureSuite(workRoot, version string, archive []byte, specs []BinarySpec) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(workRoot) == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "工具仓运行解压目录不能为空。", "empty workRoot")
	}
	absRoot, err := filepath.Abs(filepath.Clean(workRoot))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法解析工具仓运行解压目录。", workRoot, err)
	}
	targetDir := filepath.Join(absRoot, version)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", apperr.Wrap(apperr.CodeToolNotFound, "无法创建工具仓自解压目录，请检查磁盘权限。", targetDir, err)
	}

	needsExtract := false
	for _, spec := range specs {
		fp := filepath.Join(targetDir, spec.Name)
		ok, _ := verifyFileSHA256(fp, spec.SHA256)
		if !ok {
			needsExtract = true
			break
		}
	}

	if needsExtract {
		if m.logger != nil {
			m.logger.Info("toolset", fmt.Sprintf("正在自解压并校验内嵌工具组: %s", version), fmt.Sprintf("targetDir=%s", targetDir))
		}
		if err := extractZipVerified(archive, targetDir, specs); err != nil {
			return "", err
		}
		if m.logger != nil {
			m.logger.Info("toolset", fmt.Sprintf("内嵌工具组自解压与 SHA-256 校验通过: %s", version), fmt.Sprintf("count=%d", len(specs)))
		}
	}

	return targetDir, nil
}

// InspectStatus checks whether embedded tools are currently extracted and hash-verified under workRoot
// without forcing extraction.
func (m *Manager) InspectStatus(workRoot string) []ToolStatusItem {
	absRoot, err := filepath.Abs(filepath.Clean(workRoot))
	if err != nil {
		absRoot = filepath.Clean(workRoot)
	}
	targetDir := filepath.Join(absRoot, ErofsToolsVersion)

	items := make([]ToolStatusItem, 0, len(LockedErofsSpecs))
	for _, spec := range LockedErofsSpecs {
		fp := filepath.Join(targetDir, spec.Name)
		item := ToolStatusItem{
			Name:     spec.Name,
			Version:  ErofsToolsVersion,
			Role:     spec.Role,
			Path:     fp,
			Expected: spec.SHA256,
		}
		if sum, err := computeFileSHA256(fp); err == nil {
			item.Extracted = true
			item.Actual = sum
			item.Verified = strings.EqualFold(sum, spec.SHA256)
		}
		items = append(items, item)
	}
	return items
}

func extractZipVerified(rawZip []byte, targetDir string, specs []BinarySpec) error {
	zr, err := zip.NewReader(bytes.NewReader(rawZip), int64(len(rawZip)))
	if err != nil {
		return apperr.Wrap(apperr.CodeInternalError, "内嵌工具压缩包损坏。", "zip.NewReader failed", err)
	}

	expectedMap := make(map[string]string, len(specs))
	for _, s := range specs {
		expectedMap[s.Name] = strings.ToLower(s.SHA256)
	}

	seen := make(map[string]bool, len(specs))
	for _, zf := range zr.File {
		baseName := filepath.Base(zf.Name)
		wantHash, wanted := expectedMap[baseName]
		if !wanted {
			continue
		}

		rc, err := zf.Open()
		if err != nil {
			return apperr.Wrap(apperr.CodeToolNotFound, fmt.Sprintf("解压内嵌工具 %s 失败。", baseName), zf.Name, err)
		}

		destPath := filepath.Join(targetDir, baseName)
		if ok, _ := verifyFileSHA256(destPath, wantHash); ok {
			_ = rc.Close()
			seen[baseName] = true
			continue
		}

		out, err := os.CreateTemp(targetDir, "."+baseName+".extracting-*")
		if err != nil {
			_ = rc.Close()
			return apperr.Wrap(apperr.CodeToolNotFound, fmt.Sprintf("无法写入工具文件 %s（可能正被占用）。", baseName), targetDir, err)
		}
		tmpPath := out.Name()

		h := sha256.New()
		_, copyErr := io.Copy(io.MultiWriter(out, h), rc)
		closeOutErr := out.Close()
		_ = rc.Close()
		if copyErr != nil || closeOutErr != nil {
			_ = os.Remove(tmpPath)
			errCause := copyErr
			if errCause == nil {
				errCause = closeOutErr
			}
			return apperr.Wrap(apperr.CodeToolNotFound, fmt.Sprintf("写出内嵌工具 %s 数据流失败。", baseName), destPath, errCause)
		}

		gotHash := hex.EncodeToString(h.Sum(nil))
		if gotHash != wantHash {
			_ = os.Remove(tmpPath)
			return apperr.New(
				apperr.CodeInternalError,
				fmt.Sprintf("内嵌工具 %s 完整性校验未通过。", baseName),
				fmt.Sprintf("sha256 mismatch for %s: got=%s want=%s", baseName, gotHash, wantHash),
			)
		}

		_ = os.Chmod(tmpPath, 0o755)
		if err := os.Rename(tmpPath, destPath); err != nil {
			// On Windows, replacing an existing corrupted file may require removing it first.
			if _, statErr := os.Stat(destPath); statErr == nil {
				if ok, _ := verifyFileSHA256(destPath, wantHash); ok {
					_ = os.Remove(tmpPath)
					seen[baseName] = true
					continue
				}
				_ = os.Remove(destPath)
				err = os.Rename(tmpPath, destPath)
			}
			if err != nil {
				_ = os.Remove(tmpPath)
				return apperr.Wrap(apperr.CodeToolNotFound, fmt.Sprintf("激活内嵌工具 %s 失败（文件可能正在运行中）。", baseName), destPath, err)
			}
		}
		seen[baseName] = true
	}

	for _, s := range specs {
		if !seen[s.Name] {
			return apperr.New(apperr.CodeInternalError, fmt.Sprintf("内嵌工具包缺少组件：%s", s.Name), s.Name)
		}
	}
	return nil
}

func verifyFileSHA256(path, expectedHex string) (bool, error) {
	got, err := computeFileSHA256(path)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(got, expectedHex), nil
}

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	buf := make([]byte, 256*1024)
	for {
		n, rErr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return "", rErr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
