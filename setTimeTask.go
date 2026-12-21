package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const setTimeTaskName = "AutoTimeSync_SetTime"

// trySetTimeViaSystemTask 当当前进程拿不到时间特权时，
// 借助 SYSTEM 权限的一次性计划任务写入时间。SYSTEM 账户必定拥有 SeSystemtimePrivilege。
func trySetTimeViaSystemTask(t time.Time) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	unix := strconv.FormatInt(t.Unix(), 10)
	tr := `"` + exe + `" --set-time=` + unix

	out, err := runSchtasks(
		"/Create", "/TN", setTimeTaskName,
		"/TR", tr,
		"/SC", "DAILY", "/ST", "23:59",
		"/RU", "SYSTEM", "/RL", "HIGHEST", "/F",
	)
	if err != nil {
		return fmt.Errorf("创建 SYSTEM 任务失败: %s", strings.TrimSpace(out))
	}
	defer runSchtasks("/Delete", "/TN", setTimeTaskName, "/F")

	if out, err := runSchtasks("/Run", "/TN", setTimeTaskName); err != nil {
		return fmt.Errorf("运行 SYSTEM 任务失败: %s", strings.TrimSpace(out))
	}

	// 等待 slave 进程写入时间。这里用 Year 判断，墙钟时间会随系统时间跳变而更新。
	for i := 0; i < 20; i++ {
		time.Sleep(500 * time.Millisecond)
		if time.Now().Year() >= 2024 {
			return nil
		}
	}
	return errors.New("SYSTEM 任务已触发，但系统时间未更新")
}

// runSetTimeSlave 供 SYSTEM 计划任务调用：只设置时间，然后立即退出。
func runSetTimeSlave(unix int64) {
	t := time.Unix(unix, 0)
	logf("[slave] SYSTEM 任务写入时间: %s", t.UTC().Format(time.RFC3339))
	if err := SetSystemTime(t); err != nil {
		logf("[slave] 写入失败: %v", err)
		syscall.Exit(1)
	}
	logf("[slave] 写入成功")
	syscall.Exit(0)
}
