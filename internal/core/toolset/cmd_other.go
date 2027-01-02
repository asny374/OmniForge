//go:build !windows

package toolset

import (
	"context"
	"os/exec"
)

func hideWindowCmd(cmd *exec.Cmd) {}

func buildBatchCmd(ctx context.Context, cleanPath string, args []string) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, cleanPath, args...), nil
}
