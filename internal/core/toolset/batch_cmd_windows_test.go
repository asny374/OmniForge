//go:build windows

package toolset

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBug003BatchCmdSafeQuotingWithMetachars(t *testing.T) {
	// Place a .bat script under a directory containing Windows cmd metacharacters (&, ^, parens, spaces, Chinese).
	dir := filepath.Join(t.TempDir(), "R&D (测试)^1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "injected.txt")
	batPath := filepath.Join(dir, "echo&args.bat")
	// Keep %1/%2 quoted in the batch script (as standard wrappers do) so we verify
	// cmd.exe /d /s /c itself did not split on & or ^ in either the script path or arguments.
	batContent := "@echo off\r\necho ARG1=%1\r\necho ARG2=%2\r\n"
	if err := os.WriteFile(batPath, []byte(batContent), 0o755); err != nil {
		t.Fatal(err)
	}

	// Pass an arg with & that would create marker if cmd.exe parsed it unquoted!
	arg1 := "foo&echo hacked>" + marker
	arg2 := "中文 (a^b) 空格"

	cmd, err := BuildExternalToolCommand(context.Background(), batPath, arg1, arg2)
	if err != nil {
		t.Fatalf("BuildExternalToolCommand failed: %v", err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("batch command failed: %v\noutput:\n%s", err, string(out))
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("COMMAND INJECTION OCCURRED: marker file %s was created!", marker)
	}
	outStr := string(out)
	if !strings.Contains(outStr, `ARG1="`+arg1+`"`) {
		t.Fatalf("expected ARG1=%q in output, got:\n%s", `"`+arg1+`"`, outStr)
	}
	if !strings.Contains(outStr, `ARG2="`+arg2+`"`) {
		t.Fatalf("expected ARG2=%q in output, got:\n%s", `"`+arg2+`"`, outStr)
	}

	// Also verify % and " are rejected outright
	if _, err := BuildExternalToolCommand(context.Background(), batPath, "%TEMP%"); err == nil {
		t.Fatal("expected error for percent sign in batch arg")
	}
	if _, err := BuildExternalToolCommand(context.Background(), batPath, `bad"quote`); err == nil {
		t.Fatal("expected error for double quote in batch arg")
	}
}
