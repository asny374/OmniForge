// Package safepath provides symlink-, junction-, and hardlink-resistant file and directory
// creation helpers confined to an explicit extraction root directory. Zero GUI/Wails imports.
package safepath

import (
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
)

func resolveRealPathWithAncestors(absPath string) (string, error) {
	if ev, err := resolveRealPathPlatform(absPath); err == nil && ev != "" {
		return filepath.Clean(ev), nil
	}
	cur := absPath
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(absPath), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if ev, err := resolveRealPathPlatform(cur); err == nil && ev != "" {
			res := ev
			for i := len(tail) - 1; i >= 0; i-- {
				res = filepath.Join(res, tail[i])
			}
			return filepath.Clean(res), nil
		}
	}
}

// ResolveForLock returns the physical path of the nearest existing
// ancestor plus any not-yet-created suffix. Never use an unresolved
// alias as a second identity for a writer lock.
func ResolveForLock(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	cur := abs
	for {
		_, err = os.Lstat(cur)
		if err == nil {
			break
		}
		parent := filepath.Dir(cur)
		if !os.IsNotExist(err) || parent == cur {
			return "", err
		}
		cur = parent
	}
	resolved, err := resolveRealPathPlatform(cur)
	if err != nil {
		return "", err
	}
	// On Windows EvalSymlinks may return the original junction if the
	// final path could not be obtained from the handle.
	if err := CheckNoLinks(resolved); err != nil {
		return "", err
	}
	tail, err := filepath.Rel(cur, abs)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, tail), nil
}

// checkRootNotReparse verifies that rootDir itself (if it exists) is not a symlink or Windows NTFS junction.
func checkRootNotReparse(absRoot string) error {
	fi, lErr := os.Lstat(absRoot)
	if os.IsNotExist(lErr) {
		return nil
	}
	if lErr != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法检查提取根目录安全性。", absRoot, lErr)
	}
	if isReparseOrSymlink(fi) {
		return apperr.New(apperr.CodeInvalidPath, "提取根目录本身为符号链接或联接点，已拒绝操作。", absRoot)
	}
	if !fi.IsDir() {
		return apperr.New(apperr.CodeInvalidPath, "提取根路径不是目录。", absRoot)
	}
	return nil
}

// CheckNoLinks rejects an existing link or reparse point anywhere in a path.
// Check ancestors first: Lstat on a descendant would otherwise follow them.
// A missing suffix is valid for files that have not been created yet.
func CheckNoLinks(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	var parts []string
	for cur := abs; filepath.Dir(cur) != cur; cur = filepath.Dir(cur) {
		parts = append(parts, cur)
	}
	for i := len(parts) - 1; i >= 0; i-- {
		fi, err := os.Lstat(parts[i])
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if isReparseOrSymlink(fi) {
			return apperr.New(apperr.CodeInvalidPath, "路径包含符号链接或联接点，已中止操作以保留原始数据。", parts[i])
		}
	}
	return nil
}

// EnsureSafeTarget verifies that rootDir itself is not a symlink/junction, that targetPath lies
// strictly inside rootDir, and that neither targetPath itself nor any existing parent component
// between rootDir and targetPath is a symlink or Windows NTFS junction escaping rootDir.
func EnsureSafeTarget(rootDir, targetPath string) error {
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析提取根目录路径。", rootDir, err)
	}
	if err := checkRootNotReparse(absRoot); err != nil {
		return err
	}
	absTarget, err := filepath.Abs(filepath.Clean(targetPath))
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析提取目标路径。", targetPath, err)
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return apperr.New(apperr.CodeInvalidPath, "提取目标路径越出允许的根目录范围。", targetPath)
	}

	// Walk every existing component strictly below absRoot and reject any symlink/junction.
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := absRoot
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, lErr := os.Lstat(cur)
		if os.IsNotExist(lErr) {
			break
		}
		if lErr != nil {
			return apperr.Wrap(apperr.CodeInvalidPath, "无法检查目标路径组件安全性。", cur, lErr)
		}
		if isReparseOrSymlink(fi) {
			return apperr.New(apperr.CodeInvalidPath, "目标路径或其父目录存在预存符号链接/联接点，已拒绝写入。", cur)
		}
	}

	// Double-check resolved real path (including Windows junctions via GetFinalPathNameByHandle)
	// against resolved real root (catches any OS reparse alias).
	realRoot, err := resolveRealPathWithAncestors(absRoot)
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析根目录真实路径。", rootDir, err)
	}
	realTarget, err := resolveRealPathWithAncestors(absTarget)
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析目标真实路径。", targetPath, err)
	}
	realRel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || realRel == "." || !filepath.IsLocal(realRel) {
		return apperr.New(apperr.CodeInvalidPath, "解析符号链接后目标路径逃逸出提取根目录，已拒绝写入。", targetPath)
	}
	return nil
}

// MkdirAllInRoot safely creates dirPath inside rootDir without crossing any pre-existing symlink or junction.
func MkdirAllInRoot(rootDir, dirPath string, perm os.FileMode) error {
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析根目录路径。", rootDir, err)
	}
	if err := checkRootNotReparse(absRoot); err != nil {
		return err
	}
	absDir, err := filepath.Abs(filepath.Clean(dirPath))
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析目标目录路径。", dirPath, err)
	}
	if strings.EqualFold(absRoot, absDir) {
		return os.MkdirAll(absRoot, perm)
	}
	if err := EnsureSafeTarget(absRoot, absDir); err != nil {
		return err
	}
	rel, err := filepath.Rel(absRoot, absDir)
	if err != nil || !filepath.IsLocal(rel) {
		return apperr.New(apperr.CodeInvalidPath, "目标目录越出提取根目录。", dirPath)
	}
	cur := absRoot
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if fi, lErr := os.Lstat(cur); lErr == nil {
			if isReparseOrSymlink(fi) {
				return apperr.New(apperr.CodeInvalidPath, "父目录存在符号链接/联接点，已拒绝创建目录。", cur)
			}
			if !fi.IsDir() {
				return apperr.New(apperr.CodeInvalidPath, "父路径已被普通文件占用，无法创建目录。", cur)
			}
			continue
		}
		if mkErr := os.Mkdir(cur, perm); mkErr != nil && !os.IsExist(mkErr) {
			return mkErr
		}
	}
	return EnsureSafeTarget(absRoot, absDir)
}

// OpenWriteFileInRoot validates rootDir, targetPath, and all ancestors within rootDir, safely
// creates missing parent directories, rejects any pre-planted hardlink (nlink > 1) or symlink/junction
// both before open and on the opened handle before truncating, and returns a writable *os.File.
func OpenWriteFileInRoot(rootDir, targetPath string, perm os.FileMode) (*os.File, error) {
	if err := EnsureSafeTarget(rootDir, targetPath); err != nil {
		return nil, err
	}
	if err := MkdirAllInRoot(rootDir, filepath.Dir(targetPath), 0o755); err != nil {
		return nil, err
	}
	if err := EnsureSafeTarget(rootDir, targetPath); err != nil {
		return nil, err
	}
	if fi, lErr := os.Lstat(targetPath); lErr == nil {
		if isReparseOrSymlink(fi) {
			return nil, apperr.New(apperr.CodeInvalidPath, "目标路径存在预存符号链接/联接点，已拒绝覆写。", targetPath)
		}
		if fi.IsDir() {
			return nil, apperr.New(apperr.CodeInvalidPath, "目标路径是目录，无法作为文件写入。", targetPath)
		}
		if links, nErr := fileLinkCount(targetPath); nErr == nil && links > 1 {
			return nil, apperr.New(apperr.CodeInvalidPath, "目标路径存在预存硬链接（链接数大于 1），已拒绝覆写以防波及根外文件。", targetPath)
		}
	}

	// Open WITHOUT O_TRUNC first so a TOCTOU hardlink/symlink/reparse swap can never truncate an outside file.
	f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY, perm)
	if err != nil {
		return nil, err
	}
	links, isReparse, finalPath, hErr := handleLinkCountAndReparse(f)
	if hErr != nil {
		_ = f.Close()
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法核验已打开目标文件的链接属性，已中止写入。", targetPath, hErr)
	}
	if isReparse || links > 1 {
		_ = f.Close()
		return nil, apperr.New(apperr.CodeInvalidPath, "目标文件在打开时检测到硬链接或重解析点，已中止截断与写入。", targetPath)
	}
	if finalPath != "" {
		absRoot, aErr := filepath.Abs(filepath.Clean(rootDir))
		if aErr != nil {
			_ = f.Close()
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析根目录路径。", rootDir, aErr)
		}
		realRoot, rErr := resolveRealPathWithAncestors(absRoot)
		if rErr != nil {
			_ = f.Close()
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析根目录真实路径。", rootDir, rErr)
		}
		relFinal, relErr := filepath.Rel(realRoot, finalPath)
		if relErr != nil || relFinal == "." || !filepath.IsLocal(relFinal) {
			_ = f.Close()
			return nil, apperr.New(apperr.CodeInvalidPath, "已打开目标句柄的真实路径逃逸出提取根目录（疑似竞态符号链接），已中止截断与写入。", targetPath)
		}
	}
	if err := f.Truncate(0); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// WriteFileInRoot safely writes data into targetPath within rootDir.
func WriteFileInRoot(rootDir, targetPath string, data []byte, perm os.FileMode) error {
	f, err := OpenWriteFileInRoot(rootDir, targetPath, perm)
	if err != nil {
		return err
	}
	_, wErr := f.Write(data)
	clErr := f.Close()
	if wErr != nil {
		_ = os.Remove(targetPath)
		return wErr
	}
	if clErr != nil {
		_ = os.Remove(targetPath)
		return clErr
	}
	return nil
}
