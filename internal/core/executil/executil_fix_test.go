package executil

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
)

func TestRunnerTimeoutTerminatesSubprocessPromptly(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows job-object timeout test")
	}
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}
	runner := NewRunner(nil)
	start := time.Now()
	_, err = runner.Run(context.Background(), Request{
		BinaryPath: selfExe,
		Args:       []string{"-test.run=TestHelperProcess", "--"},
		Env:        []string{"GO_WANT_HELPER_PROCESS=1", "HELPER_MODE=spawn_sleep"},
		Timeout:    250 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if err == nil || apperr.AsError(err).Code != apperr.CodeToolTimeout {
		t.Fatalf("expected CodeToolTimeout, got %v", err)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("expected subprocess tree to terminate promptly after timeout, elapsed=%v", elapsed)
	}
}
