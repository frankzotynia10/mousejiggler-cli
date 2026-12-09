//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// Install and uninstall need admin rights (the task runs elevated and the
// exe lives in Program Files). When run non-elevated, relaunch this exe
// through a UAC prompt, wait for it, and read its result from a file so the
// CLI or GUI can show it.

var (
	shell32                 = syscall.NewLazyDLL("shell32.dll")
	advapi32                = syscall.NewLazyDLL("advapi32.dll")
	procShellExecuteExW     = shell32.NewProc("ShellExecuteExW")
	procGetTokenInformation = advapi32.NewProc("GetTokenInformation")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
)

type shellExecuteInfo struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIcon        uintptr
	hProcess     uintptr
}

func isElevated() bool {
	var token syscall.Token
	p, _ := syscall.GetCurrentProcess()
	if syscall.OpenProcessToken(p, syscall.TOKEN_QUERY, &token) != nil {
		return false
	}
	defer token.Close()
	var elevated, n uint32
	r, _, _ := procGetTokenInformation.Call(uintptr(token), 20, /* TokenElevation */
		uintptr(unsafe.Pointer(&elevated)), 4, uintptr(unsafe.Pointer(&n)))
	return r != 0 && elevated != 0
}

func runElevated(cmd string, args []string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(appDir(), 0o755); err != nil {
		return "", err
	}
	res := filepath.Join(appDir(), "elevated-result.txt")
	os.Remove(res)

	params := []string{cmd}
	for _, a := range append(args, "--result-file", res) {
		params = append(params, `"`+a+`"`)
	}
	sei := shellExecuteInfo{
		fMask:        0x40, // SEE_MASK_NOCLOSEPROCESS
		lpVerb:       u16("runas"),
		lpFile:       u16(self),
		lpParameters: u16(strings.Join(params, " ")),
		nShow:        0, // SW_HIDE
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))
	if r, _, e := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei))); r == 0 {
		if e == syscall.Errno(1223) { // ERROR_CANCELLED
			return "", errors.New("admin approval was declined; nothing was changed")
		}
		return "", fmt.Errorf("could not start elevated %s: %v", cmd, e)
	}
	procWaitForSingleObject.Call(sei.hProcess, 0xFFFFFFFF)
	syscall.CloseHandle(syscall.Handle(sei.hProcess))

	b, err := os.ReadFile(res)
	if err != nil {
		return "", fmt.Errorf("elevated %s finished without reporting a result", cmd)
	}
	os.Remove(res)
	status, msg, _ := strings.Cut(string(b), "\n")
	if status != "OK" {
		return "", errors.New(msg)
	}
	return msg, nil
}
