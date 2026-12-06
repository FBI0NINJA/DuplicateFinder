//go:build !windows

package main

import "errors"

func runPowerShell(script string) (string, error) {
	return "", errors.New("the folder dialog is only available on Windows")
}
