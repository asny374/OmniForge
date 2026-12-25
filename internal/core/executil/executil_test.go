package executil

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
)

// TestHelperProcess acts as a self-contained child executable when GO_WANT_HELPER_PROCESS=1,
// allowing us to copy the test binary itself into a directory with Chinese characters & spaces!
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	mode := os.Getenv("HELPER_MODE")
	switch mode {
	case "echo":
		wd, _ := os.Getwd()
		os.Stdout.WriteString("WD=" + wd + "\nARGS=" + strings.Join(os.Args[3:], "|"))
		os.Exit(0)
	case "fail":
		os.Stderr.WriteString("fatal: bad superblock magic")
		os.Exit(42)
	case "sleep":
		time.Sleep(5 * time.Second)
		os.Exit(0)
	case "spawn_sleep":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		child := exec.Command(exe, "-test.run=TestHelperProcess", "--")
		child.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "HELPER_MODE=sleep")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(3)
		}
		time.Sleep(5 * time.Second)
		_ = child.Wait()
		os.Exit(0)
	}
	os.Exit(0)
}

func TestRunnerChineseAndSpacePathsNonZeroAndTimeout(t *testing.T) {
	logger, err := applog.New(applog.Config{
		LogDir:   filepath.Join(t.TempDir(), "运行 日志"),
		MinLevel: applog.LevelDebug,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()

	// Copy our own test binary into a directory & filename containing Chinese characters and spaces!
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}
	toolDir := filepath.Join(t.TempDir(), "工具仓 目录 With Spaces")
	workDir := filepath.Join(t.TempDir(), "工程 目录 测试 A", "分区 解包")
	if err := os.MkdirAll(toolDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	copiedBin := filepath.Join(toolDir, "模拟工具 测试版.exe")
	rawExe, err := os.ReadFile(selfExe)
	if err != nil {
		t.Fatalf("ReadFile selfExe: %v", err)
	}
	if err := os.WriteFile(copiedBin, rawExe, 0o755); err != nil {
		t.Fatalf("WriteFile copiedBin: %v", err)
	}

	runner := NewRunner(logger)

	// 1. Chinese + space binary path, working dir, and arguments
	argPath := filepath.Join(workDir, "小米 15 Pro 原包.img")
	res, err := runner.Run(context.Background(), Request{
		BinaryPath: copiedBin,
		Args:       []string{"-test.run=TestHelperProcess", "--", argPath, "参数 带空格"},
		WorkDir:    workDir,
		Env:        []string{"GO_WANT_HELPER_PROCESS=1", "HELPER_MODE=echo"},
		Timeout:    30 * time.Second,
	})
	if err != nil {
		t.Fatalf("expected success with Chinese/space paths, got err: %v", err)
	}
	if !strings.Contains(res.Stdout, argPath) || !strings.Contains(res.Stdout, "参数 带空格") {
		t.Fatalf("stdout did not preserve Chinese/space arguments: %q", res.Stdout)
	}

	// 2. Non-zero exit code -> OF-5002 with exit code 42 and stderr summary
	_, err = runner.Run(context.Background(), Request{
		BinaryPath: copiedBin,
		Args:       []string{"-test.run=TestHelperProcess", "--"},
		Env:        []string{"GO_WANT_HELPER_PROCESS=1", "HELPER_MODE=fail"},
		Timeout:    30 * time.Second,
	})
	if err == nil {
		t.Fatal("expected non-zero exit error")
	}
	ae := apperr.AsError(err)
	if ae.Code != apperr.CodeToolNonZeroExit || ae.ExitCode == nil || *ae.ExitCode != 42 {
		t.Fatalf("expected OF-5002 exit=42, got %+v", ae)
	}

	// 3. Timeout -> OF-5003
	_, err = runner.Run(context.Background(), Request{
		BinaryPath: copiedBin,
		Args:       []string{"-test.run=TestHelperProcess", "--"},
		Env:        []string{"GO_WANT_HELPER_PROCESS=1", "HELPER_MODE=sleep"},
		Timeout:    300 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("expected timeout error")
	}
	aeTimeout := apperr.AsError(err)
	if aeTimeout.Code != apperr.CodeToolTimeout {
		t.Fatalf("expected OF-5003 timeout, got %+v", aeTimeout)
	}
	_ = exec.Command // keep import tidy check happy if needed
}
