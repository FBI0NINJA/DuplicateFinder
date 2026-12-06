//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	user32         = syscall.NewLazyDLL("user32.dll")
	shell32        = syscall.NewLazyDLL("shell32.dll")
	procConsoleWnd = kernel32.NewProc("GetConsoleWindow")
	procShowWindow = user32.NewProc("ShowWindow")
	procShellExec  = shell32.NewProc("ShellExecuteW")
)

// hideConsole hides the console window the program starts with, so it behaves
// like a normal desktop app.
func hideConsole() {
	h, _, _ := procConsoleWnd.Call()
	if h != 0 {
		procShowWindow.Call(h, 0) // SW_HIDE
	}
}

// openURLWindows opens the address in the default browser.
func openURLWindows(url string) {
	op, _ := syscall.UTF16PtrFromString("open")
	target, _ := syscall.UTF16PtrFromString(url)
	procShellExec.Call(0, uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(target)), 0, 0, 1)
}

// pickFolder opens the Windows folder picker and returns the chosen folder.
func pickFolder() (string, error) {
	return runPowerShell(`Add-Type -AssemblyName System.Windows.Forms | Out-Null
$f = New-Object System.Windows.Forms.FolderBrowserDialog
$f.Description = "Choose a folder to check for duplicates"
$f.ShowNewFolderButton = $false
if ($f.ShowDialog() -eq "OK") { Write-Output $f.SelectedPath }`)
}
