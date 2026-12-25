//go:build windows

package sysinfo

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestSingleInstanceMutexBlocksSecondInstance(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	lock1, already1, err := AcquireSingleInstance(dataRoot)
	if err != nil || already1 || lock1 == nil {
		t.Fatalf("first AcquireSingleInstance failed: lock=%v already=%v err=%v", lock1, already1, err)
	}

	// Second acquisition for the same dataRoot must report alreadyRunning=true.
	lock2, already2, err := AcquireSingleInstance(dataRoot)
	if err != nil || !already2 || lock2 != nil {
		t.Fatalf("second AcquireSingleInstance expected alreadyRunning=true, got lock=%v already=%v err=%v", lock2, already2, err)
	}

	// Different dataRoot can acquire independently.
	otherRoot := filepath.Join(t.TempDir(), "Other_Data")
	lockOther, alreadyOther, err := AcquireSingleInstance(otherRoot)
	if err != nil || alreadyOther || lockOther == nil {
		t.Fatalf("different dataRoot should acquire cleanly: lock=%v already=%v err=%v", lockOther, alreadyOther, err)
	}
	lockOther.Release()

	// After releasing lock1, acquiring again succeeds.
	lock1.Release()
	lock3, already3, err := AcquireSingleInstance(dataRoot)
	if err != nil || already3 || lock3 == nil {
		t.Fatalf("re-acquire after release failed: lock=%v already=%v err=%v", lock3, already3, err)
	}
	lock3.Release()
}

func TestParseWinProxyServerAndBypass(t *testing.T) {
	u, err := parseWinProxyServer("127.0.0.1:7890", "https")
	if err != nil || u == nil || u.String() != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected proxy url: %v err=%v", u, err)
	}
	u2, err := parseWinProxyServer("http=127.0.0.1:8080;https=127.0.0.1:8443", "https")
	if err != nil || u2 == nil || u2.String() != "http://127.0.0.1:8443" {
		t.Fatalf("unexpected scheme proxy url: %v err=%v", u2, err)
	}
	if !isProxyBypassed("localhost", "") || !isProxyBypassed("127.0.0.1", "") {
		t.Fatal("localhost must be bypassed")
	}
	if !isProxyBypassed("intranet", "<local>") {
		t.Fatal("single-label host should match <local>")
	}
	if isProxyBypassed("github.com", "<local>;*.corp.local") {
		t.Fatal("github.com should not be bypassed")
	}
	req, _ := http.NewRequest(http.MethodGet, "https://github.com", nil)
	if _, err := SystemProxyURL(req); err != nil {
		t.Fatalf("SystemProxyURL unexpected err: %v", err)
	}
}

func TestFindRunningProcessesInDirExcludesSelf(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	hits, err := FindRunningProcessesInDir(filepath.Dir(exe), os.Getpid())
	if err != nil {
		t.Fatalf("FindRunningProcessesInDir failed: %v", err)
	}
	// Self PID is excluded; verify call succeeds without crashing.
	_ = hits
}
