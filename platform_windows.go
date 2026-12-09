//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procSendInput               = user32.NewProc("SendInput")
	procSetThreadExecutionState = kernel32.NewProc("SetThreadExecutionState")
	procCreateMutexW            = kernel32.NewProc("CreateMutexW")
	procOpenMutexW              = kernel32.NewProc("OpenMutexW")
	procAttachConsole           = kernel32.NewProc("AttachConsole")

	procGetLastInputInfo          = user32.NewProc("GetLastInputInfo")
	procGetForegroundWindow       = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId  = user32.NewProc("GetWindowThreadProcessId")
	procQueryFullProcessImageName = kernel32.NewProc("QueryFullProcessImageNameW")
	procPowerSettingRegister      = syscall.NewLazyDLL("powrprof.dll").NewProc("PowerSettingRegisterNotification")
	procGetTickCount              = kernel32.NewProc("GetTickCount")
	procOpenInputDesktop          = user32.NewProc("OpenInputDesktop")
	procCloseDesktop              = user32.NewProc("CloseDesktop")
	procGetUserObjectInformationW = user32.NewProc("GetUserObjectInformationW")
)

const (
	inputMouse      = 0
	mouseeventfMove = 0x0001

	esContinuous      = 0x80000000
	esSystemRequired  = 0x00000001
	esDisplayRequired = 0x00000002

	errorAlreadyExists = 183
	attachParent       = ^uintptr(0) // ATTACH_PARENT_PROCESS (-1)

	createNoWindow = 0x08000000
)

type mouseInput struct {
	dx, dy      int32
	mouseData   uint32
	dwFlags     uint32
	time        uint32
	dwExtraInfo uintptr
}

// input mirrors the Win32 INPUT struct for the mouse case (40 bytes on x64).
type input struct {
	typ uint32
	mi  mouseInput
}

// jiggle sends a relative mouse move of 0,0. Windows treats it as user input
// (resets idle timer, wakes displays) but the cursor does not move, so it
// never interferes with real mouse use.
// jiggle moves the pointer 1px right and straight back in one atomic
// SendInput call, so nothing can land in between and the pointer ends where
// it started. A zero-distance move does reset the idle timer, but in
// practice it didn't wake monitors that were already off (screens stayed
// dark at window start and Teams went Away). A real move wakes them.
func jiggle() error { return sendMoves([2]int32{1, 0}, [2]int32{-1, 0}) }

// zeroJiggle is the old zero-distance move, kept only so `jiggler test` can
// show whether this machine honors it.
func zeroJiggle() error { return sendMoves([2]int32{0, 0}) }

// foregroundApp names the exe owning the foreground window. Used to explain
// a jiggle that didn't count: Windows drops injected input while an
// elevated (admin) window has focus.
func foregroundApp() string {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return "(none)"
	}
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	h, err := syscall.OpenProcess(0x1000 /* PROCESS_QUERY_LIMITED_INFORMATION */, false, pid)
	if err != nil {
		return fmt.Sprintf("pid %d", pid)
	}
	defer syscall.CloseHandle(h)
	var buf [260]uint16
	n := uint32(len(buf))
	if r, _, _ := procQueryFullProcessImageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return fmt.Sprintf("pid %d", pid)
	}
	return filepath.Base(syscall.UTF16ToString(buf[:n]))
}

// watchDisplay logs every display on/off/dim transition as Windows sees it
// (GUID_CONSOLE_DISPLAY_STATE), so the log shows whether monitors were on.
var displayCallback uintptr // kept alive for the process lifetime

// powerBroadcastSetting mirrors POWERBROADCAST_SETTING with a DWORD payload.
type powerBroadcastSetting struct {
	guid   syscall.GUID
	length uint32
	data   uint32
}

func watchDisplay(lg *log.Logger) {
	guid := syscall.GUID{Data1: 0x6FE69556, Data2: 0x704A, Data3: 0x47A0,
		Data4: [8]byte{0x8F, 0x24, 0xC2, 0x8D, 0x93, 0x6F, 0xDA, 0x47}}
	displayCallback = syscall.NewCallback(func(ctx, typ uintptr, setting *powerBroadcastSetting) uintptr {
		if typ != 0x8013 /* PBT_POWERSETTINGCHANGE */ || setting == nil {
			return 0
		}
		state := setting.data
		names := map[uint32]string{0: "OFF", 1: "ON", 2: "DIMMED"}
		lg.Printf("display %s (Windows)", names[state])
		return 0
	})
	params := struct{ callback, context uintptr }{displayCallback, 0}
	var handle uintptr
	if r, _, _ := procPowerSettingRegister.Call(uintptr(unsafe.Pointer(&guid)), 2, /* DEVICE_NOTIFY_CALLBACK */
		uintptr(unsafe.Pointer(&params)), uintptr(unsafe.Pointer(&handle))); r != 0 {
		lg.Printf("display watch unavailable (error %d)", r)
	}
}

// idleSeconds is the system idle time Teams and the screen timeout use.
func idleSeconds() uint32 {
	var lii struct{ cbSize, dwTime uint32 }
	lii.cbSize = 8
	procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&lii)))
	now, _, _ := procGetTickCount.Call()
	return (uint32(now) - lii.dwTime) / 1000
}

func sendMoves(moves ...[2]int32) error {
	ins := make([]input, len(moves))
	for i, m := range moves {
		ins[i] = input{typ: inputMouse, mi: mouseInput{dx: m[0], dy: m[1], dwFlags: mouseeventfMove}}
	}
	n, _, err := procSendInput.Call(uintptr(len(ins)), uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0]))
	if int(n) != len(ins) {
		return fmt.Errorf("SendInput: %v", err)
	}
	return nil
}

// sessionLocked reports whether the input desktop is the lock screen.
// Windows silently drops injected input there (SendInput still reports
// success), so this is the only way to know the jiggle was blocked.
func sessionLocked() bool {
	h, _, _ := procOpenInputDesktop.Call(0, 0, 0x0001 /* DESKTOP_READOBJECTS */)
	if h == 0 {
		return true // the secure desktop can't be opened from a user process
	}
	defer procCloseDesktop.Call(h)
	var buf [64]uint16
	var needed uint32
	r, _, _ := procGetUserObjectInformationW.Call(h, 2 /* UOI_NAME */, uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2), uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return false // can't tell; assume unlocked rather than spam the log
	}
	return !strings.EqualFold(syscall.UTF16ToString(buf[:]), "Default")
}

// awakeKeeper owns a locked OS thread, because SetThreadExecutionState's
// ES_CONTINUOUS request is per-thread and goroutines otherwise migrate.
type awakeKeeper struct{ ch chan bool }

func newAwakeKeeper() *awakeKeeper {
	k := &awakeKeeper{ch: make(chan bool)}
	go func() {
		runtime.LockOSThread()
		for on := range k.ch {
			flags := uintptr(esContinuous)
			if on {
				flags |= esDisplayRequired | esSystemRequired
			}
			procSetThreadExecutionState.Call(flags)
		}
		procSetThreadExecutionState.Call(esContinuous)
	}()
	return k
}

func (k *awakeKeeper) Set(on bool) { k.ch <- on }
func (k *awakeKeeper) Close()      { close(k.ch) }

var mutexHandle uintptr

const mutexName = `Local\` + appName

// loopRunning reports whether a `jiggler run` loop is alive in this logon
// session: it holds the named mutex for its whole lifetime, and the OS
// releases it if the process dies. No output parsing, locale-independent.
func loopRunning() bool {
	name, _ := syscall.UTF16PtrFromString(mutexName)
	h, _, err := procOpenMutexW.Call(0x00100000 /* SYNCHRONIZE */, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		// The elevated loop's mutex exists but a non-elevated caller (GUI,
		// status, Stream Deck) isn't allowed to open it: that still means
		// it's running.
		return err == syscall.ERROR_ACCESS_DENIED
	}
	syscall.CloseHandle(syscall.Handle(h))
	return true
}

func singleInstance() (func(), error) {
	name, _ := syscall.UTF16PtrFromString(mutexName)
	h, _, err := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return nil, err
	}
	if errno, ok := err.(syscall.Errno); ok && errno == errorAlreadyExists {
		syscall.CloseHandle(syscall.Handle(h))
		return nil, errors.New("already running")
	}
	mutexHandle = h
	return func() { syscall.CloseHandle(syscall.Handle(mutexHandle)) }, nil
}

// attachParentConsole: the exe is built as a GUI-subsystem binary so the
// scheduled task never flashes a console window. When run from a terminal,
// reattach to that terminal so CLI output is visible.
func attachParentConsole() {
	// Output already redirected (e.g. `jiggler test | Out-Host`): keep it.
	// Piping also makes PowerShell wait for this GUI-subsystem exe.
	if os.Stdout != nil {
		if _, err := os.Stdout.Stat(); err == nil {
			return
		}
	}
	if r, _, _ := procAttachConsole.Call(attachParent); r == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = f
		os.Stderr = f
		fmt.Println()
	}
}

// notify shows a topmost message box. Used where the result must be seen
// even if the console output got lost (PowerShell doesn't wait for GUI exes).
func notify(text string, ok bool) {
	flags := uintptr(0x40 | 0x10000 | 0x40000) // INFO | SETFOREGROUND | TOPMOST
	if !ok {
		flags = 0x10 | 0x10000 | 0x40000 // ERROR
	}
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(u16(text))),
		uintptr(unsafe.Pointer(u16("Mouse Jiggler test"))), flags)
}

// installDir is admin-only (Program Files): the task runs elevated, so its
// exe must not be replaceable by anything running as the normal user.
func installDir() string {
	base := os.Getenv("ProgramFiles")
	if base == "" {
		base = `C:\Program Files`
	}
	return filepath.Join(base, appName)
}

// legacyInstallDir is where versions before elevation installed to.
func legacyInstallDir() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", appName)
}

func schtasks(args ...string) (string, error) {
	cmd := exec.Command("schtasks.exe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// A running exe can't be overwritten or deleted, but it can be renamed.
	// Move the old one aside so an upgrade works even if a copy is still
	// running (the task hasn't fully stopped, or a settings window is open).
	old := dst + ".old"
	os.Remove(old) // leftover from a previous upgrade; fails harmlessly if in use
	if err := os.Rename(tmp, dst); err == nil {
		return nil
	}
	if err := os.Rename(dst, old); err != nil && !os.IsNotExist(err) {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Rename(old, dst) // put the old one back
		os.Remove(tmp)
		return err
	}
	os.Remove(old) // succeeds once nothing is running it; else cleaned up next install
	return nil
}

func install(cfg *config) (string, error) {
	if !isElevated() {
		return runElevated("install", cfg.flagArgs())
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := installDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(dir, "jiggler.exe")

	// Stop any running copy so the exe can be replaced and picks up changes.
	schtasks("/End", "/TN", taskName)
	if !strings.EqualFold(filepath.Clean(self), filepath.Clean(target)) {
		if err := copyFile(self, target); err != nil {
			return "", fmt.Errorf("copy to %s: %w", target, err)
		}
	}


	u, err := user.Current()
	if err != nil {
		return "", err
	}
	xmlText := taskXML(u.Username, target, "run", cfg.sched)

	// schtasks /XML expects UTF-16 LE with BOM.
	xmlPath := filepath.Join(appDir(), "task.xml")
	_ = os.MkdirAll(appDir(), 0o755)
	u16 := utf16.Encode([]rune(xmlText))
	buf := make([]byte, 2+2*len(u16))
	buf[0], buf[1] = 0xFF, 0xFE
	for i, c := range u16 {
		buf[2+2*i] = byte(c)
		buf[3+2*i] = byte(c >> 8)
	}
	if err := os.WriteFile(xmlPath, buf, 0o644); err != nil {
		return "", err
	}

	if out, err := schtasks("/Create", "/TN", taskName, "/XML", xmlPath, "/F"); err != nil {
		return "", fmt.Errorf("schtasks /Create failed (%v): %s", err, out)
	}
	// Save only once the task exists; the task's `run` reads this file.
	if err := cfg.save(); err != nil {
		return "", fmt.Errorf("save config: %w", err)
	}
	if out, err := schtasks("/Run", "/TN", taskName); err != nil {
		return "", fmt.Errorf("task created but failed to start: %s", out)
	}
	// Only now that the new task is registered and started, remove the old
	// user-writable copy so stale shortcuts fail loudly instead of running
	// an old version. Best effort.
	if legacy := legacyInstallDir(); !strings.EqualFold(filepath.Dir(filepath.Clean(self)), filepath.Clean(legacy)) {
		os.Remove(filepath.Join(legacy, "jiggler.exe.old"))
		os.Remove(filepath.Join(legacy, "jiggler.exe"))
		os.Remove(legacy)
	}
	return fmt.Sprintf("Installed and started.\nDays: %s\nWindows: %s\nInterval: %s\nExe: %s",
		cfg.days, strings.Join(cfg.windows, ", "), cfg.interval, target), nil
}

func uninstall() (string, error) {
	if !isElevated() {
		return runElevated("uninstall", nil)
	}
	schtasks("/End", "/TN", taskName)
	if out, err := schtasks("/Delete", "/TN", taskName, "/F"); err != nil {
		return "", fmt.Errorf("schtasks /Delete failed: %s", out)
	}
	return fmt.Sprintf("Task %q removed. Files in %s and %s are safe to delete.", taskName, installDir(), appDir()), nil
}

func taskStatus() string {
	out, err := schtasks("/Query", "/TN", taskName, "/FO", "LIST")
	if err != nil {
		return "not installed"
	}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "Status" {
			return strings.TrimSpace(v)
		}
	}
	return "installed"
}
