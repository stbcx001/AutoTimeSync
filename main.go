package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var syncNowCh = make(chan struct{}, 1)

var procCreateMutexW = kernel32.NewProc("CreateMutexW")

// acquireSingleInstance 防止重复运行产生多个托盘图标。
func acquireSingleInstance() (syscall.Handle, bool) {
	name, _ := syscall.UTF16PtrFromString("Global\\AutoTimeSync_SingleInstance")
	h, _, e1 := procCreateMutexW.Call(0, 1, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return 0, false
	}
	if e1 == syscall.Errno(183) { // ERROR_ALREADY_EXISTS
		syscall.CloseHandle(syscall.Handle(h))
		return 0, false
	}
	return syscall.Handle(h), true
}

// 状态文件：提权 worker 与托盘进程之间传递最近一次同步结果。
var statusPath string

func initStatusFile() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	statusPath = filepath.Join(filepath.Dir(exe), "sync_status.txt")
}

func writeStatus(line string) {
	if statusPath == "" {
		return
	}
	_ = os.WriteFile(statusPath, []byte(line), 0644)
}

func readStatus() string {
	if statusPath == "" {
		return ""
	}
	b, err := os.ReadFile(statusPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// TriggerSync 供托盘菜单调用，请求立即执行一次同步。
func TriggerSync() {
	select {
	case syncNowCh <- struct{}{}:
	default:
	}
}

var (
	syncMu  sync.Mutex
	syncing bool
)

// runWorkerChild 以提权子进程身份执行一次“查 NTP -> 写系统时间”，结果写入状态文件。
// 该进程无托盘、无消息循环，写完即退出；权限问题在提权层解决，与托盘 UI 完全隔离。
func runWorkerChild() {
	InitLogger()
	initStatusFile()
	logf("===== worker 启动（提权写时间） =====")
	logf("worker 提权状态: elevated=%v", IsElevated())

	result, err := SyncOnce(5 * time.Second)
	if err != nil {
		logf("worker NTP 同步失败: %v", err)
		writeStatus("error|NTP 同步失败: " + err.Error())
		syscall.Exit(1)
	}

	if err := SetSystemTime(result.Time); err != nil {
		logf("worker 直接写入时间失败: %v，尝试 SYSTEM 任务兜底", err)
		if err2 := trySetTimeViaSystemTask(result.Time); err2 != nil {
			logf("worker SYSTEM 兜底也失败: %v", err2)
			writeStatus("error|写入时间失败: " + err.Error())
			syscall.Exit(2)
		}
		logf("worker SYSTEM 计划任务写入成功")
	}

	now := time.Now()
	msg := fmt.Sprintf("已同步 %s | %s | 延迟 %dms",
		now.Format("01-02 15:04:05"), result.Server, result.RTT.Milliseconds())
	writeStatus("ok|" + msg)
	logf("worker 同步成功: %s (UTC %s)", msg, result.Time.Format(time.RFC3339Nano))
	syscall.Exit(0)
}

// spawnWorker 静默拉起提权 worker。普通权限的托盘进程通过 runas 请求提权，
// 在 ConsentPromptBehaviorAdmin=0 的机器上不会弹 UAC；worker 写完时间立即退出。
func spawnWorker() bool {
	exe, err := os.Executable()
	if err != nil {
		logf("spawnWorker 取程序路径失败: %v", err)
		return false
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	args, _ := syscall.UTF16PtrFromString("--worker")
	r, _, e := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(args)),
		0,
		0, // SW_HIDE：worker 无窗口
	)
	if int(r) <= 32 {
		logf("spawnWorker 失败: %v", e)
		return false
	}
	logf("已拉起提权 worker")
	return true
}

// doSync 由托盘进程调用：拉起 worker 并等待其写入状态文件，更新托盘图标。
// 这里是普通权限进程，绝不直接调用任何需要特权的操作。
func doSync() (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			logf("同步调度异常已被拦截: %v", r)
			ok = false
		}
	}()

	syncMu.Lock()
	if syncing {
		syncMu.Unlock()
		return true
	}
	syncing = true
	syncMu.Unlock()
	defer func() {
		syncMu.Lock()
		syncing = false
		syncMu.Unlock()
	}()

	gTray.SetStatus("syncing", "正在同步时间...")

	// 清掉旧状态，避免误读上一次结果
	writeStatus("syncing|")
	if !spawnWorker() {
		gTray.SetStatus("error", "无法启动同步，请检查权限")
		return false
	}

	// 等待 worker 写状态（最多 25 秒），每 250ms 轮询一次。
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		s := readStatus()
		if strings.HasPrefix(s, "ok|") {
			msg := strings.TrimPrefix(s, "ok|")
			logf("同步成功: %s", msg)
			gTray.SetStatus("ok", truncateRunes(msg, 120))
			return true
		}
		if strings.HasPrefix(s, "error|") {
			msg := strings.TrimPrefix(s, "error|")
			logf("同步失败: %s", msg)
			gTray.SetStatus("error", truncateRunes(msg, 120))
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}

	logf("同步超时：worker 未在 25 秒内写出结果")
	gTray.SetStatus("error", "同步超时，稍后重试")
	return false
}

// syncLoop 调度同步：启动后立即一次，成功后每 30 分钟，失败后 30 秒重试。
func syncLoop() {
	// 启动后稍等，给网络预留连接时间
	<-time.After(3 * time.Second)

	for {
		ok := doSync()
		if !ok {
			// 失败后 30 秒重试，期间仍响应手动触发
			select {
			case <-syncNowCh:
				continue
			case <-time.After(30 * time.Second):
				continue
			}
		}
		// 成功后每 30 分钟一次，期间响应手动触发
		select {
		case <-syncNowCh:
			continue
		case <-time.After(30 * time.Minute):
			continue
		}
	}
}

func main() {
	// 主 goroutine 兜底：任何未捕获异常都写日志后再退出，便于定位“无声消失”。
	defer func() {
		if r := recover(); r != nil {
			logf("主流程异常: %v", r)
		}
	}()

	InitLogger()

	// worker 模式：由自身提权拉起，只写时间后退出，不创建托盘。
	for _, arg := range os.Args[1:] {
		if arg == "--worker" {
			runWorkerChild()
			return
		}
	}

	// slave 模式：SYSTEM 计划任务兜底调用，只写入时间后退出。
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, "--set-time=") {
			unix, err := strconv.ParseInt(strings.TrimPrefix(arg, "--set-time="), 10, 64)
			if err != nil {
				logf("slave 参数解析失败: %v", err)
				syscall.Exit(2)
			}
			runSetTimeSlave(unix)
			return
		}
	}

	logf("===== 托盘进程启动（普通权限） =====")
	initStatusFile()

	mutex, ok := acquireSingleInstance()
	if !ok {
		logf("已有实例正在运行，当前实例退出")
		return
	}
	defer syscall.CloseHandle(mutex)

	gTray = NewTray()
	if err := gTray.Init(); err != nil {
		logf("托盘初始化失败: %v", err)
		ShowMessageBox("启动失败", fmt.Sprintf("无法创建托盘图标：%v", err))
		return
	}
	logf("托盘图标已创建")

	// 托盘进程始终保持普通权限：不与 explorer 产生权限隔离，右键菜单/双击正常。
	go syncLoop()

	gTray.Run()
}
