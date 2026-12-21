package main

import (
	"syscall"
	"testing"
	"unsafe"
)

// TestAutoStartRegistry 实测注册表 Run 项的写入、读取、删除是否可用。
// 使用临时值名并在结束时删除，不残留、不影响真实自启项。
func TestAutoStartRegistry(t *testing.T) {
	const testValue = "AutoTimeSync_SelfTest"

	h, err := openRunKey(keyQueryValue | keySetValue)
	if err != nil {
		t.Fatalf("打开 Run 项失败: %v", err)
	}
	defer procRegCloseKey.Call(uintptr(h))

	name, _ := syscall.UTF16PtrFromString(testValue)
	data, _ := syscall.UTF16FromString(`"C:\test\AutoTimeSync.exe"`)

	// 写入
	r, _, e := procRegSetValueExW.Call(
		uintptr(h), uintptr(unsafe.Pointer(name)), 0, regSz,
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2),
	)
	if r != 0 {
		t.Fatalf("写入测试值失败: %v", e)
	}

	// 读取确认
	var typ uint32
	var buf [512]uint16
	bufLen := uint32(len(buf) * 2)
	r, _, e = procRegQueryValueExW.Call(
		uintptr(h), uintptr(unsafe.Pointer(name)), 0,
		uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bufLen)),
	)
	if r != 0 {
		// 即使读取失败也要尝试清理
		procRegDeleteValueW.Call(uintptr(h), uintptr(unsafe.Pointer(name)))
		t.Fatalf("读取测试值失败: %v", e)
	}
	got := syscall.UTF16ToString(buf[:bufLen/2])
	if got != `"C:\test\AutoTimeSync.exe"` {
		procRegDeleteValueW.Call(uintptr(h), uintptr(unsafe.Pointer(name)))
		t.Fatalf("读回内容不符: %q", got)
	}

	// 删除清理
	r, _, e = procRegDeleteValueW.Call(uintptr(h), uintptr(unsafe.Pointer(name)))
	if r != 0 {
		t.Fatalf("删除测试值失败: %v", e)
	}
}
