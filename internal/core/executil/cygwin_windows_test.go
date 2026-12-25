package executil

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
)

// Simulate a loader status without modifying the locked tool binaries.
func TestDLLInitChild(t *testing.T) {
	mode := os.Getenv("OMNIFORGE_DLL_TEST")
	if mode == "" {
		return
	}
	switch mode {
	case "once":
		path := os.Getenv("OMNIFORGE_DLL_MARK")
		if _, err := os.Stat(path); err == nil {
			os.Stdout.WriteString("recovered")
			os.Exit(0)
		}
		if err := os.WriteFile(path, []byte("started"), 0600); err != nil {
			t.Fatal(err)
		}
	case "stderr":
		os.Stderr.WriteString("diagnostic")
	case "stdout":
		os.Stdout.WriteString(" ")
	case "other":
		os.Exit(42)
	}
	windows.ExitProcess(uint32(windows.STATUS_DLL_INIT_FAILED))
}

func TestDLLInitRecovery(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode     string
		enabled  bool
		attempts int
	}{
		{"once", true, 2}, {"always", true, 3}, {"disabled", false, 1}, {"stderr", true, 1}, {"stdout", true, 1}, {"other", true, 1}, {"cancel", true, 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir()
			log, err := applog.New(applog.Config{LogDir: dir})
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.mode == "cancel" {
				ch, unsub := log.Subscribe(8)
				defer unsub()
				go func() {
					for {
						select {
						case <-ctx.Done():
							return
						case rec, ok := <-ch:
							if !ok {
								return
							}
							if rec.Level == applog.LevelWarn {
								cancel()
								return
							}
						}
					}
				}()
			}
			res, err := NewRunner(log).Run(ctx, Request{BinaryPath: exe, Args: []string{"-test.run=^TestDLLInitChild$"}, RetryDLLInit: tc.enabled,
				Env: []string{"OMNIFORGE_DLL_TEST=" + tc.mode, "OMNIFORGE_DLL_MARK=" + filepath.Join(dir, "标记 文件")}, Timeout: 15 * time.Second})
			if res.Attempts != tc.attempts {
				t.Fatalf("attempts %d expected %d: %v", res.Attempts, tc.attempts, err)
			}
			switch tc.mode {
			case "once":
				if err != nil || res.Stdout != "recovered" || res.ExitCode != 0 {
					t.Fatalf("%+v %v", res, err)
				}
				records, _ := log.Query(applog.Filter{Keyword: "0xC0000142"})
				if len(records) != 1 || records[0].Level != applog.LevelWarn {
					t.Fatalf("missing startup warning: %+v", records)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("lost cancellation: %v", err)
				}
			case "other":
				if err == nil || res.ExitCode != 42 {
					t.Fatal(res, err)
				}
			default:
				if err == nil || !dllInitFailed(res.ExitCode) || !strings.Contains(apperr.AsError(err).UserMessage, "0xC0000142") {
					t.Fatal(res, err)
				}
			}
		})
	}
}
