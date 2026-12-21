package main

import (
	"testing"
	"unsafe"
)

// TestSystemTimeLayout 锁定 SYSTEMTIME 的内存布局。
// Windows SYSTEMTIME 由 8 个 uint16 组成，共 16 字节；若字段错位，
// SetSystemTime 会写入错误时间。此测试防止该问题复发。
func TestSystemTimeLayout(t *testing.T) {
	if got := unsafe.Sizeof(systemTime{}); got != 16 {
		t.Fatalf("systemTime 大小应为 16 字节，实际 %d 字节", got)
	}
	var st systemTime
	base := uintptr(unsafe.Pointer(&st))
	fields := []struct {
		name string
		ptr  uintptr
		want uintptr
	}{
		{"Year", uintptr(unsafe.Pointer(&st.Year)), 0},
		{"Month", uintptr(unsafe.Pointer(&st.Month)), 2},
		{"DayOfWeek", uintptr(unsafe.Pointer(&st.DayOfWeek)), 4},
		{"Day", uintptr(unsafe.Pointer(&st.Day)), 6},
		{"Hour", uintptr(unsafe.Pointer(&st.Hour)), 8},
		{"Minute", uintptr(unsafe.Pointer(&st.Minute)), 10},
		{"Second", uintptr(unsafe.Pointer(&st.Second)), 12},
		{"Milliseconds", uintptr(unsafe.Pointer(&st.Milliseconds)), 14},
	}
	for _, f := range fields {
		if off := f.ptr - base; off != f.want {
			t.Fatalf("%s 偏移应为 %d，实际 %d", f.name, f.want, off)
		}
	}
}

// TestPrivilegeConstant 确认 SeSystemtimePrivilege 的索引值。
// winnt.h: #define SE_SYSTEMTIME_PRIVILEGE (19L)
func TestPrivilegeConstant(t *testing.T) {
	if seSystemtimePrivilegeIndex != 19 {
		t.Fatalf("SeSystemtimePrivilege 索引应为 19，实际 %d", seSystemtimePrivilegeIndex)
	}
}
