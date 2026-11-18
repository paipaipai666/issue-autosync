//go:build windows

package execx

import "os/exec"

func configureProcessGroup(_ *exec.Cmd) {}

// ShellCommand returns the OS shell executable and arguments for running a shell script.
func ShellCommand(script string) (string, []string) {
	return "cmd", []string{"/C", script}
}
