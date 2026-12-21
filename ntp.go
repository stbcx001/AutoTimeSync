package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

// NTP 时间戳以 1900-01-01 为起点，Unix 时间戳以 1970-01-01 为起点，相差 70 年。
const ntpToUnixOffset = 2208988800

// NTP 服务器列表，全部使用国内节点，失败时自动顺延到下一个。
var ntpServers = []string{
	"ntp.aliyun.com",   // 阿里云公共 NTP
	"ntp.ntsc.ac.cn",   // 国家授时中心（中科院）
	"cn.pool.ntp.org",  // 国内 NTP 池
	"ntp.sjtu.edu.cn",  // 上海交通大学
	"time1.aliyun.com", // 阿里云备用节点
}

type ntpResult struct {
	Server string
	Time   time.Time
	RTT    time.Duration
}

// queryNTP 向单个 NTP 服务器查询标准时间。
//
// 设计要点：NTP 走 UDP，时间直接从响应包的 Transmit Timestamp 字段读取，
// 既不依赖本机系统时间，也不涉及 TLS 证书校验。
// 因此即使 BIOS 电池没电、系统时间回到 2019 年，也能正常对时。
//
// 注意：time.Now()/time.Since() 在 Go 内部带单调时钟读数，
// 进程运行期间的超时与 RTT 计算不受系统时间跳变影响。
func queryNTP(server string, timeout time.Duration) (*ntpResult, error) {
	addr := net.JoinHostPort(server, "123")
	conn, err := net.DialTimeout("udp", addr, timeout)
	if err != nil {
		return nil, fmt.Errorf("连接 %s 失败: %w", server, err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}

	// LI=0 (无告警), VN=4 (NTPv4), Mode=3 (客户端) => 0x23
	req := make([]byte, 48)
	req[0] = 0x23

	start := time.Now()
	if _, err := conn.Write(req); err != nil {
		return nil, fmt.Errorf("发送 NTP 请求失败: %w", err)
	}

	resp := make([]byte, 48)
	n, err := conn.Read(resp)
	if err != nil {
		return nil, fmt.Errorf("接收 NTP 响应失败: %w", err)
	}
	rtt := time.Since(start)
	if n < 48 {
		return nil, fmt.Errorf("NTP 响应数据不完整: %d 字节", n)
	}

	// Leap Indicator = 3 表示服务器自身未同步，结果不可信
	if (resp[0]>>6)&0x03 == 3 {
		return nil, fmt.Errorf("%s 时钟未同步", server)
	}
	stratum := resp[1]
	if stratum == 0 || stratum >= 16 {
		return nil, fmt.Errorf("%s Stratum 无效 (%d)", server, stratum)
	}

	// Transmit Timestamp 位于第 40~47 字节，64 位定点：高 32 位秒，低 32 位小数
	t64 := binary.BigEndian.Uint64(resp[40:48])
	secs := int64(t64>>32) - ntpToUnixOffset
	nanos := int64((t64 & 0xFFFFFFFF) * 1000000000 >> 32)
	if secs <= 0 {
		return nil, fmt.Errorf("%s 返回非法时间戳", server)
	}

	// 加上半个往返时延，补偿网络传输滞后
	serverTime := time.Unix(secs, nanos).UTC().Add(rtt / 2)
	return &ntpResult{Server: server, Time: serverTime, RTT: rtt}, nil
}

// SyncOnce 依次尝试所有 NTP 服务器，返回第一个成功的结果。
func SyncOnce(timeout time.Duration) (*ntpResult, error) {
	var lastErr error
	for _, server := range ntpServers {
		result, err := queryNTP(server, timeout)
		if err == nil {
			return result, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("未配置 NTP 服务器")
	}
	return nil, lastErr
}
