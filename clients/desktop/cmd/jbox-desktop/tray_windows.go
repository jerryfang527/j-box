//go:build windows

package main

import (
	"context"
	_ "embed"
	"log"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"jbox/clients/core/store"
	"jbox/clients/daemon/controller"
)

// A dependency-free Windows notification-area (system tray) icon built on
// user32/shell32 alone: a hidden message window receives the tray callback,
// a right-click popup menu drives connect/disconnect, kernel switching and
// exit, and a left click brings the J-Box window back to the foreground.

const (
	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmApp           = 0x8000
	trayCallbackMsg = wmApp + 1
	// trayRefreshMsg is posted by background goroutines so the tray tip is
	// repainted on the message-loop thread, the one that owns the window.
	trayRefreshMsg = wmApp + 2
	// trayStatusInterval is how often the connection state is re-read so the
	// tooltip follows changes made from the web UI as well as the menu.
	trayStatusInterval = 2 * time.Second

	trayClassNameStr = "JBoxDesktopTrayWindow"
	trayIconID       = 1
	trayIconResID    = 32512 // IDI_APPLICATION

	trayTooltipDisconnected = "J-Box - 未连接"
	trayTooltipConnected    = "J-Box - 已连接"
	trayTooltipPaused       = "J-Box - 已暂停"
)

const (
	nimAdd    = 0
	nimModify = 1
	nimDelete = 2
)

const (
	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
)

const (
	mfString    = 0x00000000
	mfSeparator = 0x00000800
	tpmRightBtn = 0x0002
	tpmReturnID = 0x0100
)

// Popup menu command identifiers.
const (
	trayCmdOpen   = 1
	trayCmdToggle = 2
	trayCmdKernel = 3
	trayCmdQuit   = 4
)

type point struct {
	x int32
	y int32
}

// msg mirrors the Win32 MSG structure (48 bytes on amd64).
type msg struct {
	hwnd    syscall.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

// wndClassExW mirrors WNDCLASSEXW (80 bytes on amd64).
type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     syscall.Handle
	hIcon         syscall.Handle
	hCursor       syscall.Handle
	hbrBackground syscall.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       syscall.Handle
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// notifyIconDataW mirrors NOTIFYICONDATAW (976 bytes on amd64). The unused
// balloon fields are declared so cbSize matches what shell32 expects.
type notifyIconDataW struct {
	cbSize           uint32
	hWnd             syscall.Handle
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            syscall.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uTimeout         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         guid
	hBalloonIcon     syscall.Handle
}

// Compile-time layout assertions: a bad size would make Win32 reject the
// structs at runtime, so fail the build instead.
var (
	_ [unsafe.Sizeof(point{}) - 8]byte
	_ [8 - unsafe.Sizeof(point{})]byte
	_ [unsafe.Sizeof(msg{}) - 48]byte
	_ [48 - unsafe.Sizeof(msg{})]byte
	_ [unsafe.Sizeof(wndClassExW{}) - 80]byte
	_ [80 - unsafe.Sizeof(wndClassExW{})]byte
	_ [unsafe.Sizeof(notifyIconDataW{}) - 976]byte
	_ [976 - unsafe.Sizeof(notifyIconDataW{})]byte
)

var (
	modUser32  = syscall.NewLazyDLL("user32.dll")
	modShell32 = syscall.NewLazyDLL("shell32.dll")
	modKernel  = syscall.NewLazyDLL("kernel32.dll")

	procRegisterClassExW   = modUser32.NewProc("RegisterClassExW")
	procUnregisterClassW   = modUser32.NewProc("UnregisterClassW")
	procCreateWindowExW    = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow      = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW     = modUser32.NewProc("DefWindowProcW")
	procLoadIconW          = modUser32.NewProc("LoadIconW")
	procCreateIconFromRes  = modUser32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon        = modUser32.NewProc("DestroyIcon")
	procCreatePopupMenu    = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW        = modUser32.NewProc("AppendMenuW")
	procDestroyMenu        = modUser32.NewProc("DestroyMenu")
	procTrackPopupMenu     = modUser32.NewProc("TrackPopupMenu")
	procSetForegroundWnd   = modUser32.NewProc("SetForegroundWindow")
	procGetCursorPos       = modUser32.NewProc("GetCursorPos")
	procPostMessageW       = modUser32.NewProc("PostMessageW")
	procGetMessageW        = modUser32.NewProc("GetMessageW")
	procTranslateMessage   = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW   = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage    = modUser32.NewProc("PostQuitMessage")
	procShellNotifyIconW   = modShell32.NewProc("Shell_NotifyIconW")
	procRegisterWindowMsgW = modUser32.NewProc("RegisterWindowMessageW")
	procGetModuleHandleW   = modKernel.NewProc("GetModuleHandleW")
	trayWindowProcedureRef uintptr // keeps the callback alive for the process
)

// taskbarCreatedMsg is the message Explorer broadcasts once its taskbar has
// been (re)created; tray icons do not survive that, so they must be re-added.
// It is registered in runTray before the window exists (0 = unavailable).
var taskbarCreatedMsg uint32

var (
	trayStateMu sync.Mutex
	trayCtrl    *controller.Controller
	trayAppURL  string
	trayOnQuit  func()
	trayHWND    syscall.Handle
	trayIconH   syscall.Handle
	trayIconOwn bool // true when trayIconH must be released via DestroyIcon
	// trayState caches the controller state for the message-loop thread. The
	// window procedure must never call into the controller: a connect holds
	// the controller lock for seconds and would freeze the message pump.
	trayState string

	// trayActionMu serialises the slow menu actions (connect / disconnect /
	// kernel switch) so rapid clicks cannot overlap them.
	trayActionMu sync.Mutex
)

// embeddedTrayICO is the J-Box application icon (16/32/48/256 px PNG-in-ICO),
// baked into the binary so the tray icon works without external files.
//
//go:embed jbox.ico
var embeddedTrayICO []byte

// runTray creates the notification-area icon and blocks in the Win32 message
// loop on the calling goroutine (which is locked to its OS thread, as Win32
// windows are thread-affine). onQuit runs before the loop terminates.
func runTray(appURL string, ctrl *controller.Controller, onQuit func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	trayStateMu.Lock()
	trayCtrl = ctrl
	trayAppURL = appURL
	trayOnQuit = onQuit
	trayState = controller.StateDisconnected
	trayStateMu.Unlock()

	taskbarCreatedMsg = registerTaskbarCreated()

	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, err := syscall.UTF16PtrFromString(trayClassNameStr)
	if err != nil {
		log.Printf("tray: class name: %v", err)
		return
	}

	trayWindowProcedureRef = syscall.NewCallback(trayWndProc)
	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   trayWindowProcedureRef,
		hInstance:     syscall.Handle(hInstance),
		lpszClassName: className,
	}
	if r, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		log.Printf("tray: RegisterClassExW: %v", callErr)
		return
	}
	defer func() {
		_, _, _ = procUnregisterClassW.Call(uintptr(unsafe.Pointer(className)), hInstance)
	}()

	// A plain, never-shown window: no WS_VISIBLE means it is invisible, and
	// unlike a message-only window it reliably receives the tray callback.
	hwnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		0,
		0,
		0, 0, 0, 0,
		0, 0,
		hInstance,
		0,
	)
	if hwnd == 0 {
		log.Printf("tray: CreateWindowExW: %v", callErr)
		return
	}
	trayStateMu.Lock()
	trayHWND = syscall.Handle(hwnd)
	trayStateMu.Unlock()

	addTrayIcon(syscall.Handle(hwnd))

	// Keep the tooltip in step with the connection state however it changes
	// (menu, web UI, Wi-Fi pause patrol). The probe runs off the message
	// thread and only posts a message when the state actually changes.
	watchStop := make(chan struct{})
	defer close(watchStop)
	go trayStatusWatcher(watchStop, syscall.Handle(hwnd))

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 { // 0 = WM_QUIT, -1 = error
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	// Loop is over: make sure the icon is gone and the window destroyed even
	// when we left through WM_QUIT rather than the menu.
	deleteTrayIcon(syscall.Handle(hwnd))
	_, _, _ = procDestroyWindow.Call(hwnd)
	releaseTrayIcon()
	trayStateMu.Lock()
	trayHWND = 0
	trayStateMu.Unlock()
}

// requestTrayExit asks the tray message loop to stop; safe from any goroutine.
func requestTrayExit() {
	trayStateMu.Lock()
	hwnd := trayHWND
	trayStateMu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
	}
}

func trayWndProc(hwnd syscall.Handle, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case trayCallbackMsg:
		// The low word of lParam carries the mouse message.
		switch uint32(lParam) & 0xffff {
		case wmLButtonUp:
			openTrayWindow()
			return 0
		case wmRButtonUp:
			showTrayMenu(hwnd)
			return 0
		}
	case wmClose:
		_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	case trayRefreshMsg:
		refreshTrayTooltip(hwnd)
		return 0
	}
	if taskbarCreatedMsg != 0 && message == taskbarCreatedMsg {
		// Explorer (re)started: every tray icon was discarded, so re-add
		// ours with the current tooltip.
		addTrayIcon(hwnd)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
	return r
}

// registerTaskbarCreated returns the ID of the "TaskbarCreated" window
// message, or 0 when it cannot be registered.
func registerTaskbarCreated() uint32 {
	name, err := syscall.UTF16PtrFromString("TaskbarCreated")
	if err != nil {
		return 0
	}
	id, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(name)))
	return uint32(id)
}

// trayStatusWatcher re-reads the connection state until stop is closed and
// asks the message loop to repaint the tooltip whenever it changed.
func trayStatusWatcher(stop <-chan struct{}, hwnd syscall.Handle) {
	ticker := time.NewTicker(trayStatusInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			syncTrayState(hwnd)
		}
	}
}

// syncTrayState refreshes the cached controller state and posts a repaint to
// the tray window when it differs from the cached one. It blocks on the
// controller while a connect is in flight, so it must run off the message
// loop.
func syncTrayState(hwnd syscall.Handle) {
	trayStateMu.Lock()
	ctrl := trayCtrl
	previous := trayState
	trayStateMu.Unlock()

	state := controller.StateDisconnected
	if ctrl != nil {
		state = ctrl.Status().State
	}

	trayStateMu.Lock()
	changed := state != previous
	trayState = state
	trayStateMu.Unlock()
	if changed {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), trayRefreshMsg, 0, 0)
	}
}

// trayTooltip is the tray text for a controller state.
func trayTooltip(state string) string {
	switch state {
	case controller.StateConnected:
		return trayTooltipConnected
	case controller.StatePaused:
		return trayTooltipPaused
	}
	return trayTooltipDisconnected
}

// refreshTrayTooltip updates the tooltip in place (NIM_MODIFY). If the
// shell no longer knows the icon, it is re-added instead.
func refreshTrayTooltip(hwnd syscall.Handle) {
	trayStateMu.Lock()
	icon := trayIconH
	tip := trayTooltip(trayState)
	trayStateMu.Unlock()
	if icon == 0 {
		return
	}
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   hwnd,
		uID:    trayIconID,
		uFlags: nifTip,
		hIcon:  icon,
	}
	utf16Into(nid.szTip[:], tip)
	if r, _, _ := procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid))); r == 0 {
		addTrayIcon(hwnd)
	}
}

func openTrayWindow() {
	trayStateMu.Lock()
	url := trayAppURL
	trayStateMu.Unlock()
	if url == "" {
		return
	}
	if err := openBrowserWindow(url); err != nil {
		log.Printf("tray: open window: %v", err)
	}
}

func showTrayMenu(hwnd syscall.Handle) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer func() { _, _, _ = procDestroyMenu.Call(menu) }()

	appendMenuItem(menu, mfString, trayCmdOpen, "打开 J-Box 窗口")
	appendMenuItem(menu, mfString, trayCmdToggle, trayToggleLabel())
	appendMenuItem(menu, mfString, trayCmdKernel, "切换内核 (Sing-Box / Mihomo)")
	appendMenuItem(menu, mfSeparator, 0, "")
	appendMenuItem(menu, mfString, trayCmdQuit, "退出 J-Box")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	// Required so the menu dismisses when the user clicks elsewhere.
	_, _, _ = procSetForegroundWnd.Call(uintptr(hwnd))
	cmd, _, _ := procTrackPopupMenu.Call(
		menu,
		tpmRightBtn|tpmReturnID,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		uintptr(hwnd),
		0,
	)
	// Standard workaround: post a benign message so the menu closes cleanly.
	_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmNull, 0, 0)

	handleTrayCommand(uint32(cmd))
}

func appendMenuItem(menu uintptr, flags uintptr, id uint32, text string) {
	var textPtr uintptr
	if text != "" {
		if s, err := syscall.UTF16PtrFromString(text); err == nil {
			textPtr = uintptr(unsafe.Pointer(s))
		}
	}
	_, _, _ = procAppendMenuW.Call(menu, flags, uintptr(id), textPtr)
}

func trayToggleLabel() string {
	trayStateMu.Lock()
	state := trayState
	trayStateMu.Unlock()
	if state == controller.StateConnected {
		return "断开代理"
	}
	return "连接代理"
}

// handleTrayCommand dispatches a popup-menu command. Anything slower than a
// syscall (opening the window, connect / disconnect, kernel switch, the
// quit hook) runs on its own goroutine: this is called from the window
// procedure, and blocking it stalls the Win32 message loop, i.e. the whole
// tray.
func handleTrayCommand(id uint32) {
	trayStateMu.Lock()
	ctrl := trayCtrl
	onQuit := trayOnQuit
	hwnd := trayHWND
	trayStateMu.Unlock()

	switch id {
	case trayCmdOpen:
		go openTrayWindow()
	case trayCmdToggle, trayCmdKernel:
		go runTrayAction(id, ctrl, hwnd)
	case trayCmdQuit:
		go func() {
			if onQuit != nil {
				onQuit()
			}
			// WM_QUIT must be raised on the message-loop thread, so close
			// the window here instead of calling PostQuitMessage, which
			// would only signal this goroutine's (non-existent) queue.
			if hwnd != 0 {
				_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
			}
		}()
	}
}

// runTrayAction performs a slow menu action off the message loop and
// refreshes the tray state once it finished. Overlapping invocations are
// dropped rather than queued, so a double click cannot toggle twice.
func runTrayAction(id uint32, ctrl *controller.Controller, hwnd syscall.Handle) {
	if ctrl == nil || !trayActionMu.TryLock() {
		return
	}
	defer trayActionMu.Unlock()
	defer syncTrayState(hwnd)

	switch id {
	case trayCmdToggle:
		if ctrl.Status().State == controller.StateConnected {
			if err := ctrl.Disconnect(); err != nil {
				log.Printf("tray: disconnect: %v", err)
			}
			return
		}
		if err := ctrl.Connect(context.Background()); err != nil {
			log.Printf("tray: connect: %v", err)
		}
	case trayCmdKernel:
		next := store.KernelMihomo
		if ctrl.Status().Kernel == store.KernelMihomo {
			next = store.KernelSingBox
		}
		if err := ctrl.SwitchKernel(context.Background(), next); err != nil {
			log.Printf("tray: switch kernel to %s: %v", next, err)
		}
	}
}

func addTrayIcon(hwnd syscall.Handle) {
	// The icon is rebuilt on every (re-)registration; release the previous
	// owned HICON so an Explorer restart cannot leak one per restart.
	releaseTrayIcon()
	hicon := loadCustomTrayIcon()
	own := hicon != 0
	if hicon == 0 {
		// Fallback: the shared default application icon (never destroyed).
		icon, _, _ := procLoadIconW.Call(0, trayIconResID)
		hicon = syscall.Handle(icon)
	} else {
		log.Printf("tray: loaded embedded jbox.ico icon")
	}
	trayStateMu.Lock()
	trayIconH = hicon
	trayIconOwn = own
	tip := trayTooltip(trayState)
	trayStateMu.Unlock()

	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             hwnd,
		uID:              trayIconID,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: trayCallbackMsg,
		hIcon:            hicon,
	}
	utf16Into(nid.szTip[:], tip)
	if r, _, callErr := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid))); r == 0 {
		log.Printf("tray: Shell_NotifyIcon(NIM_ADD): %v", callErr)
	}
}

// releaseTrayIcon destroys the custom HICON created from the embedded ICO, if
// one was loaded. Shared system icons (IDI_APPLICATION) are never destroyed.
func releaseTrayIcon() {
	trayStateMu.Lock()
	h := trayIconH
	own := trayIconOwn
	trayIconH = 0
	trayIconOwn = false
	trayStateMu.Unlock()
	if h != 0 && own {
		_, _, _ = procDestroyIcon.Call(uintptr(h))
	}
}

// loadCustomTrayIcon parses the embedded jbox.ico (6-byte ICONDIR header plus
// N 16-byte ICONDIRENTRY records, PNG payloads) and builds an HICON from the
// entry closest to 32x32 via CreateIconFromResourceEx. Returns 0 when parsing
// or creation fails so the caller can fall back to a system icon.
func loadCustomTrayIcon() syscall.Handle {
	const (
		icoHeaderSize = 6
		icoEntrySize  = 16
		iconVersion   = 0x00030000
		desired       = 32
	)
	data := embeddedTrayICO
	if len(data) < icoHeaderSize || data[2] != 1 { // type must be 1 (icon)
		return 0
	}
	count := int(data[4]) | int(data[5])<<8
	best, bestDelta := -1, -1
	for i := 0; i < count; i++ {
		off := icoHeaderSize + i*icoEntrySize
		if off+icoEntrySize > len(data) {
			break
		}
		e := data[off : off+icoEntrySize]
		w := int(e[0])
		if w == 0 {
			w = 256
		}
		size := int(e[8]) | int(e[9])<<8 | int(e[10])<<16 | int(e[11])<<24
		imgOff := int(e[12]) | int(e[13])<<8 | int(e[14])<<16 | int(e[15])<<24
		if size == 0 || imgOff+size > len(data) || imgOff < icoHeaderSize+count*icoEntrySize {
			continue
		}
		delta := w - desired
		if delta < 0 {
			delta = -delta
		}
		if bestDelta < 0 || delta < bestDelta {
			best, bestDelta = i, delta
		}
	}
	if best < 0 {
		return 0
	}
	e := data[icoHeaderSize+best*icoEntrySize : icoHeaderSize+(best+1)*icoEntrySize]
	size := int(e[8]) | int(e[9])<<8 | int(e[10])<<16 | int(e[11])<<24
	imgOff := int(e[12]) | int(e[13])<<8 | int(e[14])<<16 | int(e[15])<<24
	png := data[imgOff : imgOff+size]
	hicon, _, _ := procCreateIconFromRes.Call(
		uintptr(unsafe.Pointer(&png[0])),
		uintptr(size),
		1, // fIcon = TRUE
		iconVersion,
		desired,
		desired,
		0, // LR_DEFAULTCOLOR
	)
	return syscall.Handle(hicon)
}

func deleteTrayIcon(hwnd syscall.Handle) {
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   hwnd,
		uID:    trayIconID,
	}
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

// utf16Into copies s into a fixed-size UTF-16 buffer, truncating if needed and
// always NUL-terminating.
func utf16Into(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	src, err := syscall.UTF16FromString(s)
	if err != nil {
		dst[0] = 0
		return
	}
	if len(src) > len(dst) {
		src = src[:len(dst)]
		src[len(src)-1] = 0
	}
	copy(dst, src)
}
