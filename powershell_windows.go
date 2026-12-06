//go:build windows

package main

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
)

// runPowerShell runs a short script and returns its first line of output.
func runPowerShell(script string) (string, error) {
	cmd := exec.Command("powershell", "-NoProfile", "-STA", "-Command", script)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", errors.New("the folder dialog did not open")
	}
	line := strings.TrimSpace(strings.SplitN(out.String(), "\n", 2)[0])
	if line == "" {
		return "", errors.New("no folder was chosen")
	}
	return line, nil
}
