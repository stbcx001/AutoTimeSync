package main

import (
	"testing"
	"time"
)

// TestNTPQuery 只验证 NTP 查询与解析是否可用，不会修改系统时间。
func TestNTPQuery(t *testing.T) {
	result, err := SyncOnce(3 * time.Second)
	if err != nil {
		t.Fatalf("NTP 查询失败: %v", err)
	}
	t.Logf("服务器=%s, UTC=%s, 延迟=%v",
		result.Server, result.Time.Format(time.RFC3339), result.RTT)
	if result.Time.Year() < 2020 {
		t.Fatalf("返回时间异常，年份=%d", result.Time.Year())
	}
}
