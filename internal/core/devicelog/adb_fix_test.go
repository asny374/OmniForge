package devicelog

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
)

func TestLogcatFilterReadOnlyWhitelist(t *testing.T) {
	allowed := []string{
		"",
		"*:E",
		"ActivityManager:I *:S",
		"-s",
		"-b main",
		"-b main,crash",
		"-bmain",
		"-e FATAL",
		"-eFATAL",
		"-b system -s AndroidRuntime:E *:S",
	}
	for _, spec := range allowed {
		if _, err := parseLogcatFilterArgs(spec); err != nil {
			t.Errorf("expected read-only filter %q to be allowed, got error: %v", spec, err)
		}
	}

	forbidden := []string{
		"-c",
		"--clear",
		"-G 16M",
		"--buffer-size=16M",
		"-P \"\"",
		"-f /sdcard/out.log",
		"-b main -c",
		"*:E; id",
		"*:E && reboot",
		"$(reboot)",
		"`reboot`",
		"-b invalidbuf",
		"BadTag:Z",
	}
	for _, spec := range forbidden {
		if args, err := parseLogcatFilterArgs(spec); err == nil {
			t.Errorf("expected forbidden filter %q to be rejected, got args=%v", spec, args)
		}
	}

	// Verify StreamLogcat returns apperr before dialing when a write flag like -c is passed.
	client := &Client{Backend: BackendTCP, ServerAddr: "127.0.0.1:1"}
	err := client.StreamLogcat(context.Background(), "SER123", "-c", func(string) {})
	if err == nil || apperr.AsError(err).Code != apperr.CodePrecheckBlocked {
		t.Fatalf("expected CodePrecheckBlocked for -c flag, got %v", err)
	}
}

func TestStreamLogcatCleanCancelAndTCPHostQueryCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				for {
					cmd, err := readMockCmd(c)
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(cmd, "host:transport:"):
						_, _ = io.WriteString(c, "OKAY")
					case strings.HasPrefix(cmd, "shell:logcat"):
						_, _ = io.WriteString(c, "OKAY")
						_, _ = io.WriteString(c, "12-15 19:00:01.001 100 100 I Test: live line\n")
						// Keep open until client cancels and closes socket.
						_, _ = io.Copy(io.Discard, c)
						return
					case cmd == "host:slow-hang":
						// Never reply until client closes due to ctx cancellation.
						_, _ = io.Copy(io.Discard, c)
						return
					}
				}
			}(conn)
		}
	}()

	client := &Client{Backend: BackendTCP, ServerAddr: ln.Addr().String()}

	// 1. Clean cancellation of StreamLogcat must return nil.
	streamCtx, cancelStream := context.WithCancel(context.Background())
	gotLine := false
	err = client.StreamLogcat(streamCtx, "SER123", "*:I", func(raw string) {
		gotLine = true
		cancelStream()
	})
	if err != nil || !gotLine {
		t.Fatalf("expected clean cancel nil after receiving line, got err=%v gotLine=%v", err, gotLine)
	}

	// 2. tcpHostQuery must unblock promptly when ctx is cancelled (not wait 15s).
	qCtx, cancelQ := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelQ()
	start := time.Now()
	_, err = client.tcpHostQuery(qCtx, "host:slow-hang")
	if err == nil {
		t.Fatal("expected error from cancelled tcpHostQuery")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("tcpHostQuery did not honor context deadline promptly: elapsed=%v", time.Since(start))
	}
}

func TestSaveDictionaryAtomicNoTempLeak(t *testing.T) {
	dir := t.TempDir()
	dictPath := filepath.Join(dir, "dict.json")
	if _, err := SaveDictionary(dictPath, BuiltinDictionary()[:3]); err != nil {
		t.Fatalf("first SaveDictionary failed: %v", err)
	}
	if _, err := SaveDictionary(dictPath, BuiltinDictionary()[:5]); err != nil {
		t.Fatalf("second SaveDictionary failed: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "dict.json" {
		t.Fatalf("unexpected files left in dict dir: %+v", entries)
	}
}
