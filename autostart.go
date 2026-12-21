package main

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// CREATE_NO_WINDOW：避免从 GUI 程序调用 schtasks 时闪出控制台窗口。
const createNoWindow = 0x08000000

// 开机自启改用注册表 HKCU Run 项：
// 1) 普通权限即可写入，不再需要管理员权限（这是放弃计划任务启动托盘的关键原因）；
// 2) 登录时启动的程序本身就是普通权限，与托盘架构一致；
// 3) 写时间由 worker 单独提权完成，与启动方式无关。
const (
	hkeyCurrentUser = uintptr(0x80000001)
	keyQueryValue   = uintptr(0x0001)
	keySetValue     = uintptr(0x0002)
	regSz           = uintptr(1)
	errorNoValue    = syscall.Errno(2)

	runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue   = "AutoTimeSync"
)

var (
	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
	procRegSetValueExW   = advapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW  = advapi32.NewProc("RegDeleteValueW")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
)

// runSchtasks 仍保留：SYSTEM 计划任务兜底写时间时需要使用。
func runSchtasks(args ...string) (string, error) {
	cmd := exec.Command("schtasks", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func openRunKey(desired uintptr) (syscall.Handle, error) {
	path, _ := syscall.UTF16PtrFromString(runKeyPath)
	var h syscall.Handle
	r, _, e := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(path)),
		0,
		desired,
		uintptr(unsafe.Pointer(&h)),
	)
	if r != 0 {
		return 0, e
	}
	return h, nil
}

// IsAutoStartEnabled 查询 HKCU Run 项是否已登记本程序。
func IsAutoStartEnabled() bool {
	h, err := openRunKey(keyQueryValue)
	if err != nil {
		return false
	}
	defer procRegCloseKey.Call(uintptr(h))

	name, _ := syscall.UTF16PtrFromString(runValue)
	var valueType uint32
	var data [512]uint16
	dataLen := uint32(len(data) * 2)
	r, _, _ := procRegQueryValueExW.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(name)),
		0,
		uintptr(unsafe.Pointer(&valueType)),
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(unsafe.Pointer(&dataLen)),
	)
	return r == 0
}

// EnableAutoStart 把程序写入 HKCU Run 项，登录时自动以普通权限启动托盘。
func EnableAutoStart() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}

	h, err := openRunKey(keySetValue)
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(uintptr(h))

	name, _ := syscall.UTF16PtrFromString(runValue)
	// 用引号包裹路径，兼容带空格的安装目录。
	cmdline, _ := syscall.UTF16FromString(`"` + exe + `"`)
	r, _, e := procRegSetValueExW.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(name)),
		0,
		regSz,
		uintptr(unsafe.Pointer(&cmdline[0])),
		uintptr(len(cmdline)*2), // cbData 按字节计
	)
	if r != 0 {
		return e
	}
	return nil
}

// DisableAutoStart 从 HKCU Run 项删除本程序。
func DisableAutoStart() error {
	h, err := openRunKey(keySetValue)
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(uintptr(h))

	name, _ := syscall.UTF16PtrFromString(runValue)
	r, _, e := procRegDeleteValueW.Call(uintptr(h), uintptr(unsafe.Pointer(name)))
	if r != 0 && e != errorNoValue {
		return e
	}
	return nil
}

// ToggleAutoStart 切换开机自启状态，并把结果显示在托盘提示上。
func ToggleAutoStart() {
	if IsAutoStartEnabled() {
		if err := DisableAutoStart(); err != nil {
			logf("关闭开机自启失败: %v", err)
			gTray.SetStatus("error", truncateRunes("关闭开机自启失败: "+err.Error(), 120))
			return
		}
		logf("已关闭开机自启")
		gTray.SetStatus("idle", "开机自启已关闭 | 右键菜单可重新开启")
	} else {
		if err := EnableAutoStart(); err != nil {
			logf("开启开机自启失败: %v", err)
			gTray.SetStatus("error", truncateRunes("开启开机自启失败: "+err.Error(), 120))
			return
		}
		logf("已开启开机自启（注册表 Run 项）")
		gTray.SetStatus("ok", "开机自启已开启 | 登录后自动静默对时")
	}
}
