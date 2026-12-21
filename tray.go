package main

import (
	"encoding/binary"
	"math"
	"syscall"
	"unsafe"
)

// Windows 消息常量
const (
	wmUser      = 0x0400
	wmTrayIcon  = wmUser + 1
	wmNull      = 0x0000
	wmCommand   = 0x0111
	wmDestroy   = 0x0002
	wmRButtonUp = 0x0205
	wmLDblClick = 0x0203
)

// 托盘通知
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

// 菜单
const (
	mfString    = 0x00000000
	mfSeparator = 0x00000800
	mfChecked   = 0x00000008
)

const (
	tpmRightButton = 0x0002
)

// 菜单命令 ID
const (
	idSync uintptr = iota + 1001
	idAutoStart
	idAbout
	idExit
)

var (
	trayUser32   = syscall.NewLazyDLL("user32.dll")
	trayShell32  = syscall.NewLazyDLL("shell32.dll")
	trayKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procRegisterClassW      = trayUser32.NewProc("RegisterClassW")
	procCreateWindowExW     = trayUser32.NewProc("CreateWindowExW")
	procGetMessageW         = trayUser32.NewProc("GetMessageW")
	procTranslateMessage    = trayUser32.NewProc("TranslateMessage")
	procDispatchMessageW    = trayUser32.NewProc("DispatchMessageW")
	procDefWindowProcW      = trayUser32.NewProc("DefWindowProcW")
	procPostQuitMessage     = trayUser32.NewProc("PostQuitMessage")
	procCreatePopupMenu     = trayUser32.NewProc("CreatePopupMenu")
	procAppendMenuW         = trayUser32.NewProc("AppendMenuW")
	procTrackPopupMenu      = trayUser32.NewProc("TrackPopupMenu")
	procDestroyMenu         = trayUser32.NewProc("DestroyMenu")
	procSetForegroundWindow = trayUser32.NewProc("SetForegroundWindow")
	procGetCursorPos        = trayUser32.NewProc("GetCursorPos")
	procPostMessageW        = trayUser32.NewProc("PostMessageW")
	procCreateIconFromResEx = trayUser32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon         = trayUser32.NewProc("DestroyIcon")
	procShellNotifyIcon     = trayShell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW    = trayKernel32.NewProc("GetModuleHandleW")
	procChangeMsgFilterEx   = trayUser32.NewProc("ChangeWindowMessageFilterEx")
)

// UIPI 消息过滤：程序以管理员权限运行时，桌面 explorer（普通权限）发来的
// 托盘鼠标消息会被 Windows 拦截，导致右键菜单弹不出来。必须主动放行。
const msgfltAllow = 0x00000001

// MSG 与 POINT：Go 1.27 的 syscall 包已不再导出这两个类型，这里自行声明 Windows 原生布局。
type msg struct {
	hwnd     uintptr
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	ptX      int32
	ptY      int32
	lPrivate uint32
}

type point struct {
	X int32
	Y int32
}

// WNDCLASSW，64 位下总长 72 字节
type wndClassW struct {
	Style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
}

// NOTIFYICONDATAW，64 位下总长 976 字节
type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uTimeout         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         syscall.GUID
	hBalloonIcon     uintptr
}

// Tray 管理托盘图标与消息循环。
type Tray struct {
	hwnd  uintptr
	nid   notifyIconDataW
	icons map[string]uintptr
}

var gTray *Tray

// wndProcCallback 必须保持为包级变量，防止被 GC 回收后产生回调崩溃。
var wndProcCallback = syscall.NewCallback(trayWndProc)

func trayWndProc(hwnd, msg, wParam, lParam uintptr) (result uintptr) {
	// 这是跨 C 边界的回调，panic 会直接终结进程且无法从外部 recover，
	// 因此必须在回调内部就地拦截，保证任何异常都不会让托盘程序闪退。
	defer func() {
		if r := recover(); r != nil {
			logf("窗口回调异常已被拦截: %v", r)
			result = 0
		}
	}()

	switch msg {
	case wmTrayIcon:
		switch lParam {
		case wmRButtonUp:
			showTrayMenu(hwnd)
		case wmLDblClick:
			TriggerSync()
		}
		return 0
	case wmCommand:
		switch wParam & 0xFFFF {
		case idSync:
			TriggerSync()
		case idAutoStart:
			ToggleAutoStart()
		case idAbout:
			showAbout()
		case idExit:
			ExitApp()
		}
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

// NewTray 创建托盘对象。
func NewTray() *Tray {
	return &Tray{icons: make(map[string]uintptr)}
}

// Init 注册窗口类、创建隐藏窗口、添加托盘图标。
func (t *Tray) Init() error {
	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("AutoTimeSyncTrayClass")
	windowName, _ := syscall.UTF16PtrFromString("AutoTimeSync Hidden Window")

	// CS_DBLCLKS：让托盘窗口能收到 WM_LBUTTONDBLCLK，支持双击立即同步
	wc := wndClassW{
		Style:         0x0008,
		lpfnWndProc:   wndProcCallback,
		hInstance:     hInstance,
		lpszClassName: className,
	}
	if ret, _, _ := procRegisterClassW.Call(uintptr(unsafe.Pointer(&wc))); ret == 0 {
		return syscall.GetLastError()
	}

	t.hwnd, _, _ = procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(windowName)),
		0, 0, 0, 0, 0,
		0, 0, hInstance, 0,
	)
	if t.hwnd == 0 {
		return syscall.GetLastError()
	}

	// 放行来自普通权限 explorer 的托盘消息，否则提权运行时右键菜单无法弹出。
	// 无论成功失败都写日志，便于直接判断右键失效是不是 UIPI 拦截造成的。
	for _, m := range []uintptr{wmTrayIcon, wmCommand} {
		ret, _, e := procChangeMsgFilterEx.Call(t.hwnd, m, msgfltAllow, 0)
		if ret == 0 {
			logf("[UIPI] 放行消息 0x%X 失败: %v（仅提权运行时有影响）", m, e)
		} else {
			logf("[UIPI] 放行消息 0x%X 成功", m)
		}
	}

	// 生成四种状态的图标：空闲 / 同步中 / 成功 / 失败
	t.icons["idle"] = createClockIcon([3]byte{70, 90, 110}, [3]byte{235, 240, 245})
	t.icons["syncing"] = createClockIcon([3]byte{225, 145, 30}, [3]byte{255, 255, 255})
	t.icons["ok"] = createClockIcon([3]byte{35, 120, 205}, [3]byte{255, 255, 255})
	t.icons["error"] = createClockIcon([3]byte{200, 55, 55}, [3]byte{255, 255, 255})

	t.nid = notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             t.hwnd,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayIcon,
		hIcon:            t.icons["idle"],
	}
	copy(t.nid.szTip[:], utf16Truncate("自动时间同步 - 启动中", 127))
	if ret, _, _ := procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&t.nid))); ret == 0 {
		return syscall.GetLastError()
	}
	return nil
}

// SetStatus 更新托盘图标与悬浮提示。
func (t *Tray) SetStatus(status, tip string) {
	icon, ok := t.icons[status]
	if !ok {
		icon = t.icons["idle"]
	}
	t.nid.hIcon = icon
	t.nid.uFlags = nifIcon | nifTip
	copy(t.nid.szTip[:], utf16Truncate(tip, 127))
	procShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&t.nid)))
}

// Run 进入 Windows 消息循环，直到收到退出消息。
func (t *Tray) Run() {
	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if ret == 0 || ret == ^uintptr(0) {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// Quit 从 UI 线程外请求退出消息循环。
func (t *Tray) Quit() {
	if t != nil && t.hwnd != 0 {
		procPostMessageW.Call(t.hwnd, wmDestroy, 0, 0)
	}
}

func (t *Tray) removeIcon() {
	if t.hwnd != 0 {
		procShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&t.nid)))
	}
	for _, h := range t.icons {
		if h != 0 {
			procDestroyIcon.Call(h)
		}
	}
}

func showTrayMenu(hwnd uintptr) {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	appendMenu(hMenu, mfString, idSync, "立即同步时间(&S)")
	appendMenu(hMenu, mfSeparator, 0, "")
	flags := uintptr(mfString)
	if IsAutoStartEnabled() {
		flags |= mfChecked
	}
	appendMenu(hMenu, flags, idAutoStart, "开机自动启动(&A)")
	appendMenu(hMenu, mfString, idAbout, "关于(&B)")
	appendMenu(hMenu, mfSeparator, 0, "")
	appendMenu(hMenu, mfString, idExit, "退出(&X)")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(hwnd)
	procTrackPopupMenu.Call(hMenu, tpmRightButton, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
	procPostMessageW.Call(hwnd, wmNull, 0, 0)
	procDestroyMenu.Call(hMenu)
}

func appendMenu(hMenu uintptr, flags uintptr, id uintptr, text string) {
	p, _ := syscall.UTF16PtrFromString(text)
	procAppendMenuW.Call(hMenu, flags, id, uintptr(unsafe.Pointer(p)))
}

func showAbout() {
	ShowMessageBox("自动时间同步", "NTP 自动对时工具\r\n\r\n开机联网后自动同步，之后每 30 分钟同步一次。\r\n需要管理员权限修改系统时间。")
}

// ExitApp 清理托盘图标并结束消息循环。
func ExitApp() {
	go func() {
		if gTray != nil {
			gTray.removeIcon()
			gTray.Quit()
		}
		logf("程序退出")
		// 给消息循环一点时间处理 WM_QUIT 后彻底结束进程
		syscall.Exit(0)
	}()
}

// createClockIcon 在内存中生成一个 32x32 的时钟图标（BITMAPINFOHEADER + XOR + AND）。
func createClockIcon(bg, fg [3]byte) uintptr {
	const w, h = 32, 32
	xorSize := w * h * 4
	andSize := w * h / 8
	dib := make([]byte, 40+xorSize+andSize)

	binary.LittleEndian.PutUint32(dib[0:4], 40)   // biSize
	binary.LittleEndian.PutUint32(dib[4:8], w)    // biWidth
	binary.LittleEndian.PutUint32(dib[8:12], h*2) // biHeight: XOR + AND
	binary.LittleEndian.PutUint16(dib[12:14], 1)  // biPlanes
	binary.LittleEndian.PutUint16(dib[14:16], 32) // biBitCount
	binary.LittleEndian.PutUint32(dib[16:20], 0)  // BI_RGB
	binary.LittleEndian.PutUint32(dib[20:24], uint32(xorSize))

	pixels := dib[40 : 40+xorSize]
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := float64(x-16), float64(y-16)
			dist := math.Sqrt(dx*dx + dy*dy)
			if dist > 14 {
				continue
			}
			idx := ((h-1-y)*w + x) * 4 // DIB 自下而上存储
			color := bg
			if dist > 12.5 {
				color = fg // 外圈
			} else if (x >= 15 && x <= 17 && y >= 8 && y <= 16) || // 分针
				(y >= 15 && y <= 17 && x >= 16 && x <= 22) || // 时针
				(dist < 2.2) { // 中心点
				color = fg
			}
			pixels[idx] = color[2]   // B
			pixels[idx+1] = color[1] // G
			pixels[idx+2] = color[0] // R
			pixels[idx+3] = 255      // A
		}
	}
	// AND 掩码保持全 0：32 位图标使用 alpha 通道表示透明

	hIcon, _, _ := procCreateIconFromResEx.Call(
		uintptr(unsafe.Pointer(&dib[0])), uintptr(len(dib)),
		1, 0x00030000, w, h, 0,
	)
	return hIcon
}

// utf16Truncate 将字符串转成以 0 结尾的 uint16 数组，并按符文数量截断。
func utf16Truncate(s string, maxRunes int) []uint16 {
	runes := []rune(s)
	if len(runes) > maxRunes {
		runes = runes[:maxRunes]
	}
	out := make([]uint16, 0, len(runes)+1)
	for _, r := range runes {
		out = append(out, uint16(r))
	}
	return append(out, 0)
}
