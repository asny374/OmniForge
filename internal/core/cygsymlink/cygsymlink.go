// Package cygsymlink handles the translation and healing between POSIX symbolic links
// in Android filesystems (EROFS / ext4) and Cygwin's Windows symlink representation.
//
// Spec Section 11.6 mitigation:
//   - Standard Windows users lack SeCreateSymbolicLinkPrivilege for native NTFS reparse points.
//   - Cygwin tools (mkfs.erofs / extract.erofs) represent symlinks as files marked with
//     FILE_ATTRIBUTE_SYSTEM containing "!<symlink>\xff\xfe" + UTF-16LE(target) + "\x00\x00".
//   - Non-Cygwin Go readers (tar stream builder, go-erofs, directory walkers) see regular files
//     unless explicitly decoded, while file copy/archive operations can strip FILE_ATTRIBUTE_SYSTEM.
//   - This package provides lossless bidirectional encoding, decoding, and pre-pack attribute healing.
package cygsymlink

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"omniforge/internal/core/apperr"
)

var (
	cygwinMagic = []byte("!<symlink>")
	utf16LEBOM  = []byte{0xFF, 0xFE}
)

const maxCookieBytes = 10 + 2 + 4096*2 + 4

// EncodeCookie builds the exact byte payload expected by cygwin1.dll for a POSIX symlink target.
func EncodeCookie(target string) []byte {
	u16 := utf16.Encode([]rune(target))
	out := make([]byte, 0, len(cygwinMagic)+len(utf16LEBOM)+(len(u16)+1)*2)
	out = append(out, cygwinMagic...)
	out = append(out, utf16LEBOM...)
	for _, codeUnit := range u16 {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], codeUnit)
		out = append(out, b[0], b[1])
	}
	// Trailing UTF-16LE NUL terminator (0x00, 0x00)
	out = append(out, 0x00, 0x00)
	return out
}

// DecodeCookie parses a Cygwin symlink byte payload (supporting both UTF-16LE BOM and legacy UTF-8/ASCII).
func DecodeCookie(raw []byte) (string, bool) {
	if len(raw) < len(cygwinMagic)+1 || !bytes.HasPrefix(raw, cygwinMagic) {
		return "", false
	}
	body := raw[len(cygwinMagic):]
	if bytes.HasPrefix(body, utf16LEBOM) {
		u16Bytes := body[len(utf16LEBOM):]
		if len(u16Bytes)%2 != 0 {
			u16Bytes = u16Bytes[:len(u16Bytes)-1]
		}
		units := make([]uint16, 0, len(u16Bytes)/2)
		for i := 0; i+2 <= len(u16Bytes); i += 2 {
			v := binary.LittleEndian.Uint16(u16Bytes[i : i+2])
			if v == 0 {
				break
			}
			units = append(units, v)
		}
		return string(utf16.Decode(units)), true
	}

	// Legacy ASCII / UTF-8 null-terminated Cygwin symlink cookie
	if nul := bytes.IndexByte(body, 0); nul >= 0 {
		body = body[:nul]
	}
	return string(body), true
}

// Write creates or overwrites path on disk as a Cygwin-compatible symlink pointing to target,
// setting the Windows FILE_ATTRIBUTE_SYSTEM flag without requiring Administrator privileges.
func Write(path, target string) error {
	cleanPath := filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0o755); err != nil {
		return apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建符号链接父目录。", cleanPath, err)
	}

	// Clear existing system/readonly attributes before overwriting on Windows
	if _, err := os.Lstat(cleanPath); err == nil {
		_ = clearSpecialAttributes(cleanPath)
		_ = os.Remove(cleanPath)
	}

	cookie := EncodeCookie(target)
	if err := os.WriteFile(cleanPath, cookie, 0o644); err != nil {
		return apperr.Wrap(apperr.CodeImageUnpackFailed, "写入 Cygwin 符号链接文件失败。", fmt.Sprintf("path=%s target=%s", cleanPath, target), err)
	}
	if err := markSystemAttribute(cleanPath); err != nil {
		return apperr.Wrap(apperr.CodeImageUnpackFailed, "设置 Cygwin 符号链接系统属性失败。", cleanPath, err)
	}
	return nil
}

// Read inspects path and reports whether it represents a symbolic link (either native OS symlink
// or Cygwin !<symlink> cookie, even if FILE_ATTRIBUTE_SYSTEM was stripped during file copy).
func Read(path string) (target string, isSymlink bool, err error) {
	cleanPath := filepath.Clean(path)
	info, err := os.Lstat(cleanPath)
	if err != nil {
		return "", false, err
	}

	if info.Mode()&os.ModeSymlink != 0 {
		linkTarget, rErr := os.Readlink(cleanPath)
		if rErr != nil {
			return "", false, rErr
		}
		return filepath.ToSlash(linkTarget), true, nil
	}

	if !info.Mode().IsRegular() || info.Size() < int64(len(cygwinMagic)+1) || info.Size() > maxCookieBytes {
		return "", false, nil
	}

	f, err := os.Open(cleanPath)
	if err != nil {
		return "", false, err
	}
	defer f.Close()

	var hdr [10]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return "", false, nil
	}
	if !bytes.Equal(hdr[:], cygwinMagic) {
		return "", false, nil
	}

	rest, err := io.ReadAll(io.LimitReader(f, maxCookieBytes))
	if err != nil {
		return "", false, err
	}
	full := append(hdr[:], rest...)
	decoded, ok := DecodeCookie(full)
	return decoded, ok, nil
}

// ScanTree scans rootDir and returns a map of relative POSIX path (e.g. "etc/link_prop") -> symlink target.
func ScanTree(rootDir string) (map[string]string, error) {
	cleanRoot := filepath.Clean(rootDir)
	out := make(map[string]string)

	err := filepath.WalkDir(cleanRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == cleanRoot || d.IsDir() {
			return nil
		}
		target, isLink, rErr := Read(p)
		if rErr != nil {
			return rErr
		}
		if isLink {
			rel, relErr := filepath.Rel(cleanRoot, p)
			if relErr != nil {
				return relErr
			}
			out[filepath.ToSlash(rel)] = target
		}
		return nil
	})
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "扫描目录树符号链接失败。", cleanRoot, err)
	}
	return out, nil
}

// HealTreeForCygwin ensures every symlink in rootDir (both detected !<symlink> / OS symlinks
// and any symlink recorded in expectedLinks that wasn't intentionally replaced by the user)
// carries the proper Cygwin UTF-16LE cookie and Windows FILE_ATTRIBUTE_SYSTEM attribute
// prior to invoking Cygwin mkfs.erofs.
func HealTreeForCygwin(rootDir string, expectedLinks map[string]string) (int, error) {
	cleanRoot := filepath.Clean(rootDir)
	healed := 0

	// First pass: heal any file in rootDir that is an OS symlink or !<symlink> cookie missing System attribute
	err := filepath.WalkDir(cleanRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == cleanRoot || d.IsDir() {
			return nil
		}
		target, isLink, rErr := Read(p)
		if rErr != nil {
			return rErr
		}
		if !isLink {
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		// Convert native OS symlink or missing-attribute !<symlink> into canonical Cygwin system-attribute cookie
		if info.Mode()&os.ModeSymlink != 0 || !hasSystemAttribute(p) {
			if err := Write(p, target); err != nil {
				return err
			}
			healed++
		}
		return nil
	})
	if err != nil {
		return healed, apperr.Wrap(apperr.CodeImageRepackFailed, "修复目录树 Cygwin 符号链接属性失败。", cleanRoot, err)
	}

	// Second pass: if expectedLinks lists a relative path that doesn't exist at all on disk (e.g. skipped during copy),
	// do NOT resurrect deleted files silently — only heal if file still exists as a plain text target stub of 0 bytes?
	// No: if user deleted a symlink intentionally, respect deletion; if it exists with !<symlink>, pass 1 already healed it.
	absRoot, err := filepath.Abs(cleanRoot)
	if err != nil {
		return healed, apperr.Wrap(apperr.CodeInvalidPath, "无法解析符号链接根目录路径。", cleanRoot, err)
	}
	for relPosix, target := range expectedLinks {
		raw := strings.TrimSpace(relPosix)
		if raw == "" || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "\\") || strings.Contains(raw, ":") {
			continue
		}
		relClean := filepath.Clean(filepath.FromSlash(raw))
		if relClean == "" || relClean == "." || filepath.IsAbs(relClean) || filepath.VolumeName(relClean) != "" || !filepath.IsLocal(relClean) {
			continue
		}
		fullPath := filepath.Join(absRoot, relClean)
		relCheck, relErr := filepath.Rel(absRoot, fullPath)
		if relErr != nil || relCheck == "." || !filepath.IsLocal(relCheck) {
			continue
		}
		if _, isLink, rErr := Read(fullPath); rErr == nil && isLink && !hasSystemAttribute(fullPath) {
			if err := Write(fullPath, target); err != nil {
				return healed, err
			}
			healed++
		}
	}

	return healed, nil
}
