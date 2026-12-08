//go:build !linux

package main

import "os/exec"

// hideTyping is the non-Linux fallback (development machines): the stty tool.
func hideTyping(fd uintptr) (restore func(), err error) {
	if err := exec.Command("stty", "-echo").Run(); err != nil {
		return nil, err
	}
	return func() { _ = exec.Command("stty", "echo").Run() }, nil
}
