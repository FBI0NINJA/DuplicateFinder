//go:build !windows

package main

import (
	"errors"
	"os/exec"
	"runtime"
	"strings"
)

func hideConsole() {}

func openURLWindows(url string) {}

// pickFolder asks the system file manager for a folder where that is possible.
func pickFolder() (string, error) {
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("osascript", "-e", `POSIX path of (choose folder with prompt "Choose a folder to check for duplicates")`).Output()
		if err != nil {
			return "", errors.New("the folder dialog was closed")
		}
		return strings.TrimSpace(string(out)), nil
	}
	out, err := exec.Command("zenity", "--file-selection", "--directory", "--title=Choose a folder to check for duplicates").Output()
	if err != nil {
		return "", errors.New("no folder dialog is available here, type or paste the path instead")
	}
	return strings.TrimSpace(string(out)), nil
}
