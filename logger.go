package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	logMu   sync.Mutex
	logPath string
)

// InitLogger 把日志放在 exe 同级目录，方便直接打开排查。
func InitLogger() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	logPath = filepath.Join(filepath.Dir(exe), "autotime.log")
	logf("===== 程序启动 =====")
}

func logf(format string, args ...interface{}) {
	logMu.Lock()
	defer logMu.Unlock()
	if logPath == "" {
		return
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	// 日志超过 1MB 时清空重写，避免长期运行占用过多磁盘空间
	if info, err := f.Stat(); err == nil && info.Size() > 1024*1024 {
		f.Truncate(0)
		f.Seek(0, 0)
	}
	ts := time.Now().Format("2006-01-02 15:04:05")
	fmt.Fprintf(f, "[%s] %s\n", ts, fmt.Sprintf(format, args...))
}

// truncateRunes 按字符数截断字符串，避免中文被从中间切断。
func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}
