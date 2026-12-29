//go:build windows

package sys

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

const (
	esContinuous     uintptr = 0x80000000
	esSystemRequired uintptr = 0x00000001

	dwmwaUseImmersiveDarkModeOld uintptr = 19
	dwmwaUseImmersiveDarkMode    uintptr = 20
	dwmwaBorderColor             uintptr = 34

	spiGetWorkArea uintptr = 0x0030
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procSetThreadExecState   = kernel32.NewProc("SetThreadExecutionState")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")

	user32                      = syscall.NewLazyDLL("user32.dll")
	procGetDpiForWindow         = user32.NewProc("GetDpiForWindow")
	procGetDpiForSystem         = user32.NewProc("GetDpiForSystem")
	procSystemParametersInfoW   = user32.NewProc("SystemParametersInfoW")

	dwmapi                    = syscall.NewLazyDLL("dwmapi.dll")
	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")

	sleepMu    sync.Mutex
	sleepReqCh chan bool

	memDetectOnce sync.Once
	totalMemMB    uint64
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type winRect struct {
	Left, Top, Right, Bottom int32
}

// SystemTotalMemoryMB 检测本机物理内存容量（MB），用于低配机器自动降载保护
func SystemTotalMemoryMB() uint64 {
	memDetectOnce.Do(func() {
		if err := procGlobalMemoryStatusEx.Find(); err == nil {
			var ms memoryStatusEx
			ms.Length = uint32(unsafe.Sizeof(ms))
			r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
			if r != 0 && ms.TotalPhys > 0 {
				totalMemMB = ms.TotalPhys / (1024 * 1024)
			}
		}
	})
	return totalMemMB
}

// IsLowSpecHardware 判断当前电脑是否为低内存（<= 8.5GB）或老款少核 CPU（<= 4 线程）
func IsLowSpecHardware() bool {
	if runtime.NumCPU() <= 4 {
		return true
	}
	mb := SystemTotalMemoryMB()
	return mb > 0 && mb <= 8704
}

// FitWindowToWorkArea 自适应低分辨率笔记本与高缩放屏幕（如 1366×768 或 1080p@150%=1280×720 DIP），防止窗口超出任务栏
func FitWindowToWorkArea(wantW, wantH int) (w, h int) {
	w, h = wantW, wantH
	if err := procSystemParametersInfoW.Find(); err != nil {
		return w, h
	}
	var rc winRect
	r, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&rc)), 0)
	if r == 0 || rc.Right <= rc.Left || rc.Bottom <= rc.Top {
		return w, h
	}
	scale := 1.0
	if err := procGetDpiForSystem.Find(); err == nil {
		if dpi, _, _ := procGetDpiForSystem.Call(); dpi >= 72 && dpi <= 480 {
			scale = float64(dpi) / 96.0
		}
	}
	availW := int(float64(rc.Right-rc.Left)/scale) - 20
	availH := int(float64(rc.Bottom-rc.Top)/scale) - 20
	if availW >= 920 && w > availW {
		w = availW
	}
	if availH >= 560 && h > availH {
		h = availH
	}
	return w, h
}

// WindowDPIScale 返回指定窗口所在显示器的真实 DPI 缩放倍率（如 125% 返回 1.25）
func WindowDPIScale(hwnd uintptr) float64 {
	if hwnd == 0 {
		return 1.0
	}
	if err := procGetDpiForWindow.Find(); err == nil {
		dpi, _, _ := procGetDpiForWindow.Call(hwnd)
		if dpi >= 72 && dpi <= 480 {
			return float64(dpi) / 96.0
		}
	}
	return 1.0
}

// SyncWindowFrameTheme 同步 Windows 11 无标题栏窗口外边框沉浸式明暗属性（顶栏已由 GPU 页面自绘，零 DWM 顶栏重绘延迟）
func SyncWindowFrameTheme(hwnd uintptr, dark bool) {
	if hwnd == 0 {
		return
	}
	var darkFlag int32
	if dark {
		darkFlag = 1
	}
	borderCol := uint32(0xFFFFFFFF)
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&darkFlag)), 4)
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkModeOld, uintptr(unsafe.Pointer(&darkFlag)), 4)
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&borderCol)), 4)
}

// SetPreventSleep 开启或关闭运行期间阻止 Windows 系统自动休眠（绑定固定 OS 线程确保状态标志精准置位与清除）
func SetPreventSleep(enabled bool) {
	sleepMu.Lock()
	defer sleepMu.Unlock()

	if sleepReqCh == nil {
		if !enabled {
			return
		}
		ch := make(chan bool, 4)
		sleepReqCh = ch
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			for on := range ch {
				flags := esContinuous
				if on {
					flags |= esSystemRequired
				}
				_, _, _ = procSetThreadExecState.Call(flags)
			}
		}()
	}
	select {
	case sleepReqCh <- enabled:
	default:
	}
}
