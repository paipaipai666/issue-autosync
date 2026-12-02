//go:build windows

package execx

import "os/exec"

func configureProcessGroup(_ *exec.Cmd) {}

func ShellCommand(script string) (string, []string) {
	return "cmd", []string{"/C", script}
}
