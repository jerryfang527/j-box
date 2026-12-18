//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	appWindowTitle      = "J-Box"
	chromiumWindowClass = "Chrome_WidgetWin_1"
	swShowNormal        = 1
	swShow              = 5
	swRestore           = 9
	launchCooldown      = 2 * time.Second
)

var (
	procEnumWindows              = modUser32.NewProc("EnumWindows")
	procIsWindowVisible          = modUser32.NewProc("IsWindowVisible")
	procGetClassNameW            = modUser32.NewProc("GetClassNameW")
	procGetWindowTextW           = modUser32.NewProc("GetWindowTextW")
	procIsIconic                 = modUser32.NewProc("IsIconic")
	procShowWindow               = modUser32.NewProc("ShowWindow")
	procBringWindowToTop         = modUser32.NewProc("BringWindowToTop")
	procGetForegroundWindow      = modUser32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId = modUser32.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput        = modUser32.NewProc("AttachThreadInput")
	procGetCurrentThreadId       = modKernel.NewProc("GetCurrentThreadId")
	procShellExecuteW            = modShell32.NewProc("ShellExecuteW")

	launchMu          sync.Mutex
	lastBrowserLaunch time.Time

	enumAppWindowOnce sync.Once
	enumAppWindowCB   uintptr
	enumAppWindowMu   sync.Mutex
	enumFoundHWND     syscall.Handle
)

// findExistingAppWindow locates a visible Edge/Chromium --app window whose
// title is exactly "J-Box". Returns 0 when no such window is open.
func findExistingAppWindow() syscall.Handle {
	enumAppWindowOnce.Do(func() {
		enumAppWindowCB = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
			vis, _, _ := procIsWindowVisible.Call(hwnd)
			if vis == 0 {
				return 1
			}
			var classBuf [64]uint16
			n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&classBuf[0])), uintptr(len(classBuf)))
			if n == 0 || syscall.UTF16ToString(classBuf[:n]) != chromiumWindowClass {
				return 1
			}
			var titleBuf [128]uint16
			tn, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf)))
			if tn == 0 || syscall.UTF16ToString(titleBuf[:tn]) != appWindowTitle {
				return 1
			}
			enumFoundHWND = syscall.Handle(hwnd)
			return 0 // stop enumeration
		})
	})

	enumAppWindowMu.Lock()
	defer enumAppWindowMu.Unlock()
	enumFoundHWND = 0
	_, _, _ = procEnumWindows.Call(enumAppWindowCB, 0)
	return enumFoundHWND
}

// focusWindow restores a minimized window and brings it to the foreground.
func focusWindow(hwnd syscall.Handle) {
	if hwnd == 0 {
		return
	}
	if iconic, _, _ := procIsIconic.Call(uintptr(hwnd)); iconic != 0 {
		_, _, _ = procShowWindow.Call(uintptr(hwnd), swRestore)
	} else {
		_, _, _ = procShowWindow.Call(uintptr(hwnd), swShow)
	}
	_, _, _ = procBringWindowToTop.Call(uintptr(hwnd))
	if ok, _, _ := procSetForegroundWnd.Call(uintptr(hwnd)); ok != 0 {
		return
	}

	// Fallback when Windows denies SetForegroundWindow from a background thread:
	// temporarily attach to the current foreground window's input queue.
	fg, _, _ := procGetForegroundWindow.Call()
	if fg == 0 || fg == uintptr(hwnd) {
		return
	}
	fgTid, _, _ := procGetWindowThreadProcessId.Call(fg, 0)
	curTid, _, _ := procGetCurrentThreadId.Call()
	if fgTid != 0 && curTid != 0 && fgTid != curTid {
		_, _, _ = procAttachThreadInput.Call(curTid, fgTid, 1)
		_, _, _ = procBringWindowToTop.Call(uintptr(hwnd))
		_, _, _ = procSetForegroundWnd.Call(uintptr(hwnd))
		_, _, _ = procAttachThreadInput.Call(curTid, fgTid, 0)
	}
}

// relaunchElevated starts this executable through UAC, preserving every
// original argument and using its installation directory as the working dir.
func relaunchElevated() error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取程序路径失败: %w", err)
	}
	verb, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := syscall.UTF16PtrFromString(exePath)
	if err != nil {
		return err
	}
	args := make([]string, 0, len(os.Args)-1)
	for _, arg := range os.Args[1:] {
		args = append(args, syscall.EscapeArg(arg))
	}
	params, err := syscall.UTF16PtrFromString(strings.Join(args, " "))
	if err != nil {
		return err
	}
	workDir, err := syscall.UTF16PtrFromString(filepath.Dir(exePath))
	if err != nil {
		return err
	}

	// ShellExecuteW returns a value greater than 32 on success.
	result, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		uintptr(unsafe.Pointer(workDir)),
		swShowNormal,
	)
	if result <= 32 {
		return fmt.Errorf("以管理员身份重启失败 (code=%d): %v", result, callErr)
	}
	return nil
}

// edgePath locates the system Edge browser, preferring the stable channel in
// the standard install locations before falling back to PATH lookup.
func edgePath() string {
	for _, root := range []string{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	} {
		if st, err := os.Stat(root); err == nil && !st.IsDir() {
			return root
		}
	}
	if local := os.Getenv("LocalAppData"); local != "" {
		p := filepath.Join(local, "Microsoft", "Edge", "Application", "msedge.exe")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("msedge.exe"); err == nil {
		return p
	}
	return ""
}

// openBrowserWindow focuses an already-open J-Box app window if one exists;
// otherwise it opens appURL in an Edge --app window (falling back to the
// default protocol handler via rundll32). A short launch cooldown prevents
// rapid double-clicks from spawning duplicate windows while Edge starts up.
func openBrowserWindow(appURL string) error {
	launchMu.Lock()
	defer launchMu.Unlock()

	if hwnd := findExistingAppWindow(); hwnd != 0 {
		focusWindow(hwnd)
		return nil
	}
	if !lastBrowserLaunch.IsZero() && time.Since(lastBrowserLaunch) < launchCooldown {
		return nil
	}
	lastBrowserLaunch = time.Now()

	if edge := edgePath(); edge != "" {
		if err := startExec(edge, "--app="+appURL, "--window-size=440,820"); err == nil {
			return nil
		}
	}
	return startExec("rundll32", "url.dll,FileProtocolHandler", appURL)
}
