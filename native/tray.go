package main

import (
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

// 使用独立隐藏窗口，避免浮条随宿主重建时丢失托盘消息。
type notifyIcon struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	Title               [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	Balloon             uintptr
}

var tray notifyIcon
var notify = syscall.NewLazyDLL("shell32.dll").NewProc("Shell_NotifyIconW")
var taskbarCreated uintptr
var analysisPath string

const trayMessage = 0x8001

func trayProc(hwnd, msg, w, l uintptr) uintptr {
	if msg == taskbarCreated && taskbarCreated != 0 {
		notify.Call(0, pointer(&tray))
		return 0
	}
	if msg != trayMessage {
		return defaultMessage(hwnd, msg, w, l)
	}
	if l != 0x205 && l != 0x202 {
		return 0
	}
	var cursor point
	user.NewProc("GetCursorPos").Call(pointer(&cursor))
	menu, _, _ := user.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return 0
	}
	defer user.NewProc("DestroyMenu").Call(menu)
	user.NewProc("AppendMenuW").Call(menu, 0, 1, pointer(u16("用量分析…")))
	user.NewProc("SetForegroundWindow").Call(hwnd)
	selected, _, _ := user.NewProc("TrackPopupMenu").Call(menu, 0x102, uintptr(cursor.X), uintptr(cursor.Y), 0, hwnd, 0)
	if selected == 1 {
		cmd := exec.Command(analysisPath)
		if err := cmd.Start(); err != nil {
			user.NewProc("MessageBoxW").Call(hwnd, pointer(u16("无法启动用量分析，请检查完整安装包。")), pointer(u16("Codex Quota")), 0x10)
		} else {
			go cmd.Wait()
		}
	}
	return 0
}

func defaultMessage(hwnd, msg, w, l uintptr) uintptr {
	result, _, _ := windowDefault.Call(hwnd, msg, w, l)
	return result
}
func installTray(instance uintptr, dir string) func() {
	analysisPath = filepath.Join(dir, "quota-analysis.exe")
	taskbarCreated, _, _ = user.NewProc("RegisterWindowMessageW").Call(pointer(u16("TaskbarCreated")))
	name := u16("CodexQuotaTray")
	class := windowClass{Instance: instance, Callback: syscall.NewCallback(trayProc), Name: pointer(name)}
	class.Size = uint32(unsafe.Sizeof(class))
	if ok, _, _ := registerClass.Call(pointer(&class)); ok == 0 {
		return func() {}
	}
	hwnd, _, _ := createWindow.Call(0, pointer(name), 0, 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		return func() {}
	}
	icon, _, _ := user.NewProc("LoadIconW").Call(0, 32512)
	tray = notifyIcon{Size: uint32(unsafe.Sizeof(tray)), Window: hwnd, ID: 1, Flags: 7, Callback: trayMessage, Icon: icon}
	copy(tray.Tip[:], syscall.StringToUTF16("Codex Quota · 用量分析"))
	notify.Call(0, pointer(&tray))
	return func() { notify.Call(2, pointer(&tray)); destroyWindow.Call(hwnd) }
}
