package main

import (
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

var (
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	ntdll    = syscall.NewLazyDLL("ntdll.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	user32   = syscall.NewLazyDLL("user32.dll")

	procOpenProcessToken    = kernel32.NewProc("OpenProcessToken")
	procGetTokenInformation = advapi32.NewProc("GetTokenInformation")
	procRtlAdjustPrivilege  = ntdll.NewProc("RtlAdjustPrivilege")
	procSetSystemTime       = kernel32.NewProc("SetSystemTime")
	procShellExecuteW       = shell32.NewProc("ShellExecuteW")
	procMessageBoxW         = user32.NewProc("MessageBoxW")
)

const (
	tokenQuery = 0x0008
	// TOKEN_INFORMATION_CLASS: TokenElevation = 20（Windows SDK 定义）
	tokenElevation = 20
	// SE_SYSTEMTIME_PRIVILEGE = 19（winnt.h 定义）
	seSystemtimePrivilegeIndex = 19
	// NTSTATUS STATUS_SUCCESS
	ntStatusSuccess = 0
)

// systemTime 对应 Windows SYSTEMTIME，所有字段均为 uint16，顺序不可更改。
type systemTime struct {
	Year         uint16
	Month        uint16
	DayOfWeek    uint16
	Day          uint16
	Hour         uint16
	Minute       uint16
	Second       uint16
	Milliseconds uint16
}

// IsElevated 用 TokenElevation 判断进程是否真正处于 UAC 提权状态。
// 未提权的过滤令牌下，CheckTokenMembership 可能误判为管理员，故不用它。
func IsElevated() bool {
	var token syscall.Handle
	r, _, _ := procOpenProcessToken.Call(
		^uintptr(0), // GetCurrentProcess() 伪句柄
		uintptr(tokenQuery),
		uintptr(unsafe.Pointer(&token)),
	)
	if r == 0 {
		return false
	}
	defer syscall.CloseHandle(token)

	var elevation uint32
	var needed uint32
	r, _, _ = procGetTokenInformation.Call(
		uintptr(token), tokenElevation,
		uintptr(unsafe.Pointer(&elevation)), 4,
		uintptr(unsafe.Pointer(&needed)),
	)
	return r != 0 && elevation != 0
}

// enableTimePrivilege 用 RtlAdjustPrivilege 启用 SeSystemtimePrivilege。
// 相比自己拼接 TOKEN_PRIVILEGES 结构再调 AdjustTokenPrivileges，
// 这个 API 参数更少、没有手工内存布局，不会被结构体对齐问题坑到。
// 原型：NTSTATUS RtlAdjustPrivilege(ULONG Privilege, BOOLEAN Enable,
//
//	BOOLEAN CurrentThread, PBOOLEAN Enabled);
func enableTimePrivilege() error {
	var previous uint8
	status, _, _ := procRtlAdjustPrivilege.Call(
		uintptr(seSystemtimePrivilegeIndex),
		1, // Enable = TRUE
		0, // CurrentThread = FALSE（对整个进程生效）
		uintptr(unsafe.Pointer(&previous)),
	)
	if status != ntStatusSuccess {
		return fmt.Errorf("启用时间特权失败: NTSTATUS=0x%08X", status)
	}
	return nil
}

// SetSystemTime 启用时间特权后把 UTC 时间写入系统时钟。
func SetSystemTime(t time.Time) error {
	if err := enableTimePrivilege(); err != nil {
		return err
	}

	utc := t.UTC()
	st := systemTime{
		Year:         uint16(utc.Year()),
		Month:        uint16(utc.Month()),
		DayOfWeek:    uint16(utc.Weekday()),
		Day:          uint16(utc.Day()),
		Hour:         uint16(utc.Hour()),
		Minute:       uint16(utc.Minute()),
		Second:       uint16(utc.Second()),
		Milliseconds: uint16(utc.Nanosecond() / 1e6),
	}
	r, _, err := procSetSystemTime.Call(uintptr(unsafe.Pointer(&st)))
	if r == 0 {
		return fmt.Errorf("SetSystemTime 失败: %w", err)
	}
	return nil
}

// RelaunchAsAdmin 以管理员身份重新启动自身。
func RelaunchAsAdmin() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	args, _ := syscall.UTF16PtrFromString("--elevated")
	r, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(args)),
		0,
		1, // SW_SHOWNORMAL
	)
	return int(r) > 32
}

// ShowMessageBox 在关键时刻给出提示。
func ShowMessageBox(title, text string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x00000010)
}
