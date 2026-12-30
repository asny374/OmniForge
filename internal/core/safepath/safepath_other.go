//go:build !windows

package safepath

import (
	"os"
	"path/filepath"
	"syscall"
)

func isReparseOrSymlink(fi os.FileInfo) bool {
	if fi == nil {
		return false
	}
	return fi.Mode()&os.ModeSymlink != 0
}

func resolveRealPathPlatform(p string) (string, error) {
	return filepath.EvalSymlinks(p)
}

func fileLinkCount(path string) (uint32, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		return uint32(st.Nlink), nil
	}
	return 1, nil
}

func handleLinkCountAndReparse(f *os.File) (links uint32, isReparse bool, finalPath string, err error) {
	fi, err := f.Stat()
	if err != nil {
		return 0, false, "", err
	}
	resolved, _ := filepath.EvalSymlinks(f.Name())
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		return uint32(st.Nlink), fi.Mode()&os.ModeSymlink != 0, resolved, nil
	}
	return 1, fi.Mode()&os.ModeSymlink != 0, resolved, nil
}
