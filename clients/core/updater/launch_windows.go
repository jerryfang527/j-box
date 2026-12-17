//go:build windows

package updater

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	modShell32        = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteW = modShell32.NewProc("ShellExecuteW")
)

// LaunchInstaller runs the downloaded Inno Setup installer elevated via UAC
// in silent upgrade mode so the user only clicks Yes once and J-Box reopens
// automatically after installation finishes.
func LaunchInstaller(exePath string) error {
	verb, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := syscall.UTF16PtrFromString(exePath)
	if err != nil {
		return err
	}
	params, err := syscall.UTF16PtrFromString("/SP- /SILENT /CLOSEAPPLICATIONS")
	if err != nil {
		return err
	}
	// ShellExecuteW returns > 32 on success.
	r, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		0,
		1, // SW_SHOWNORMAL
	)
	if r <= 32 {
		return fmt.Errorf("启动安装程序失败 (code=%d): %v", r, callErr)
	}
	return nil
}
