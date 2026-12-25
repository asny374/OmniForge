package cygsymlink

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCygwinSymlinkWriteReadOverwriteAndHeal(t *testing.T) {
	root := filepath.Join(t.TempDir(), "符号链接 测试 目录", "system_ext")
	linkPath := filepath.Join(root, "bin", "toybox_中文链接")

	if err := Write(linkPath, "/system/bin/toybox"); err != nil {
		t.Fatalf("Write symlink failed: %v", err)
	}
	if !hasSystemAttribute(linkPath) {
		t.Fatal("expected FILE_ATTRIBUTE_SYSTEM to be set on Windows")
	}

	target, isLink, err := Read(linkPath)
	if err != nil || !isLink || target != "/system/bin/toybox" {
		t.Fatalf("Read mismatch: isLink=%v target=%q err=%v", isLink, target, err)
	}

	// Overwrite existing system-attribute symlink without access-denied error
	if err := Write(linkPath, "../xbin/busybox"); err != nil {
		t.Fatalf("Overwrite symlink failed: %v", err)
	}
	target2, isLink2, err := Read(linkPath)
	if err != nil || !isLink2 || target2 != "../xbin/busybox" {
		t.Fatalf("Read after overwrite mismatch: isLink=%v target=%q err=%v", isLink2, target2, err)
	}

	// Simulate user copying/extracting folder which strips FILE_ATTRIBUTE_SYSTEM
	if err := clearSpecialAttributes(linkPath); err != nil {
		t.Fatal(err)
	}
	if hasSystemAttribute(linkPath) {
		t.Fatal("expected clearSpecialAttributes to strip FILE_ATTRIBUTE_SYSTEM")
	}

	// Read must STILL detect !<symlink> magic even without System attribute
	target3, isLink3, err := Read(linkPath)
	if err != nil || !isLink3 || target3 != "../xbin/busybox" {
		t.Fatalf("Read without system attr failed: isLink=%v target=%q err=%v", isLink3, target3, err)
	}

	// Regular file must NOT be misidentified as symlink
	regPath := filepath.Join(root, "etc", "build.prop")
	if err := os.MkdirAll(filepath.Dir(regPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(regPath, []byte("ro.build.type=user\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, isRegLink, err := Read(regPath); err != nil || isRegLink {
		t.Fatalf("regular file misidentified as symlink: isLink=%v err=%v", isRegLink, err)
	}

	// HealTreeForCygwin must restore FILE_ATTRIBUTE_SYSTEM on linkPath
	links, err := ScanTree(root)
	if err != nil {
		t.Fatalf("ScanTree failed: %v", err)
	}
	if links["bin/toybox_中文链接"] != "../xbin/busybox" {
		t.Fatalf("unexpected ScanTree result: %+v", links)
	}

	healed, err := HealTreeForCygwin(root, links)
	if err != nil {
		t.Fatalf("HealTreeForCygwin failed: %v", err)
	}
	if healed != 1 || !hasSystemAttribute(linkPath) {
		t.Fatalf("expected healed=1 and system attribute restored, got healed=%d hasAttr=%v", healed, hasSystemAttribute(linkPath))
	}
}

func TestLegacyAsciiCookieDecode(t *testing.T) {
	legacy := append([]byte("!<symlink>"), []byte("/vendor/lib64/libfoo.so\x00")...)
	target, ok := DecodeCookie(legacy)
	if !ok || target != "/vendor/lib64/libfoo.so" {
		t.Fatalf("expected legacy decode '/vendor/lib64/libfoo.so', got ok=%v target=%q", ok, target)
	}
}
