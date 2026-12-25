//go:build !windows

package pluginhost

import (
	"os/exec"
	"strings"
)

func configurePluginCmd(_ *exec.Cmd) {}

func isPluginExecutableName(name string) bool {
	return name != "" && !strings.HasPrefix(name, ".")
}
