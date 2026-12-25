package sysinfo

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestCheckRequiredDiskSpaceReportsExactDeficit(t *testing.T) {
	err := CheckRequiredDiskSpace(t.TempDir(), 1<<60, "提取 payload.bin 分区")
	if err == nil {
		t.Fatal("expected insufficient space error for 1 EiB requirement")
	}
	ae := apperr.AsError(err)
	if ae.Code != apperr.CodeInsufficientSpace {
		t.Fatalf("expected %s, got %s (%s)", apperr.CodeInsufficientSpace, ae.Code, ae.UserMessage)
	}
	if !strings.Contains(ae.UserMessage, "还差") || !strings.Contains(ae.UserMessage, "提取 payload.bin 分区") {
		t.Fatalf("expected deficit and operation label in error message, got: %q", ae.UserMessage)
	}
}

func TestResolveUniqueOutputPathNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	orig := filepath.Join(dir, "system.img")

	// First time: unused -> returns original path
	got1, renamed1, err := ResolveUniqueOutputPath(orig)
	if err != nil || renamed1 || got1 != orig {
		t.Fatalf("first ResolveUniqueOutputPath got (%q, %v, %v)", got1, renamed1, err)
	}
	if err := os.WriteFile(orig, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Second time: exists -> returns system-2.img
	got2, renamed2, err := ResolveUniqueOutputPath(orig)
	if err != nil || !renamed2 || got2 != filepath.Join(dir, "system-2.img") {
		t.Fatalf("second ResolveUniqueOutputPath got (%q, %v, %v)", got2, renamed2, err)
	}
	if err := os.WriteFile(got2, []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Third time: returns system-3.img
	got3, renamed3, err := ResolveUniqueOutputPath(orig)
	if err != nil || !renamed3 || got3 != filepath.Join(dir, "system-3.img") {
		t.Fatalf("third ResolveUniqueOutputPath got (%q, %v, %v)", got3, renamed3, err)
	}

	// Compound extension .tar.gz preserved cleanly
	tgz := filepath.Join(dir, "rom.tar.gz")
	if err := os.WriteFile(tgz, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	gotTgz, renamedTgz, err := ResolveUniqueOutputPath(tgz)
	if err != nil || !renamedTgz || gotTgz != filepath.Join(dir, "rom-2.tar.gz") {
		t.Fatalf("compound ext ResolveUniqueOutputPath got (%q, %v, %v)", gotTgz, renamedTgz, err)
	}
}

func TestFormatSourceIOErrorIdentifiesFileAndStage(t *testing.T) {
	errLocked := FormatSourceIOError("解包分区镜像", `E:\USB\super.img`, syscall.Errno(32))
	ae1 := apperr.AsError(errLocked)
	if !strings.Contains(ae1.UserMessage, `E:\USB\super.img`) || !strings.Contains(ae1.UserMessage, "解包分区镜像") || !strings.Contains(ae1.UserMessage, "占用") {
		t.Fatalf("unexpected locked message: %q", ae1.UserMessage)
	}

	errUnplugged := FormatSourceIOError("回打包线刷包", `F:\ROM\miui.tgz`, syscall.Errno(1167))
	ae2 := apperr.AsError(errUnplugged)
	if !strings.Contains(ae2.UserMessage, `F:\ROM\miui.tgz`) || !strings.Contains(ae2.UserMessage, "回打包线刷包") || !strings.Contains(ae2.UserMessage, "断开") {
		t.Fatalf("unexpected unplugged message: %q", ae2.UserMessage)
	}

	errMissing := FormatSourceIOError("读取 payload.bin", `G:\ota.zip`, os.ErrNotExist)
	ae3 := apperr.AsError(errMissing)
	if !strings.Contains(ae3.UserMessage, `G:\ota.zip`) || !strings.Contains(ae3.UserMessage, "读取 payload.bin") {
		t.Fatalf("unexpected missing message: %q", ae3.UserMessage)
	}
}
