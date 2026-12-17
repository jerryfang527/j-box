//go:build !windows

package updater

import "errors"

// LaunchInstaller is only implemented on Windows (Inno Setup upgrade).
func LaunchInstaller(_ string) error {
	return errors.New("一键安装升级仅支持 Windows 客户端，请前往 GitHub Releases 手动下载")
}
