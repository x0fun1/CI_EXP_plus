package main

import "golang.org/x/sys/windows"

func showStartupError(err error) {
	caption, _ := windows.UTF16PtrFromString("交传练习室")
	message, convertErr := windows.UTF16PtrFromString("无法启动应用。\r\n\r\n" + err.Error())
	if convertErr == nil {
		_, _ = windows.MessageBox(0, message, caption, windows.MB_OK|windows.MB_ICONERROR)
	}
}
