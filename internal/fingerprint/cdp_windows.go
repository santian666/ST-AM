//go:build windows

package fingerprint

import (
	"encoding/json"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/egoist/mygo"
)

// ICoreWebView2::CallDevToolsProtocolMethod vtable 索引（基于 WebView2.h 标准 C 接口定义）
const (
	wvCallDevToolsProtocolMethod = 36
	comSOK                       = 0
	comENoInterface              = 0x80004002
)

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// COM 回调对象严禁盲目声称实现 IMarshal / INoMarshal / IAgileObject，防止 COM 跨套间封送误调越界虚表槽
var (
	iidIMarshal     = comGUID{0x00000003, 0x0000, 0x0000, [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIAgileObject = comGUID{0x94ea2b94, 0xe9cc, 0x49e0, [8]byte{0xc0, 0xff, 0xee, 0x64, 0xca, 0x8f, 0x5b, 0x90}}
	iidINoMarshal   = comGUID{0xecc8691b, 0xc1db, 0x4dc0, [8]byte{0x85, 0x5e, 0x65, 0xf6, 0xc5, 0x51, 0xaf, 0x49}}
)

type cdpCompletionHandler struct {
	vtbl *[4]uintptr
	refs int32
}

var (
	cdpVtblOnce sync.Once
	cdpVtbl     [4]uintptr
	cdpHandlers sync.Map // uintptr -> *cdpCompletionHandler
)

func cdpNativePtr(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

func initCDPVtbl() {
	cdpVtblOnce.Do(func() {
		cdpVtbl = [4]uintptr{
			// QueryInterface(this, REFIID riid, void **ppvObject)
			syscall.NewCallback(func(this, riid, out uintptr) uintptr {
				if out == 0 {
					return 0x80004003 // E_POINTER
				}
				if riid != 0 {
					iid := *(*comGUID)(cdpNativePtr(riid))
					if iid == iidIMarshal || iid == iidINoMarshal || iid == iidIAgileObject {
						*(*uintptr)(cdpNativePtr(out)) = 0
						return comENoInterface
					}
				}
				*(*uintptr)(cdpNativePtr(out)) = this
				bumpCDPRef(this, 1)
				return comSOK
			}),
			// AddRef(this)
			syscall.NewCallback(func(this uintptr) uintptr {
				return uintptr(bumpCDPRef(this, 1))
			}),
			// Release(this)
			syscall.NewCallback(func(this uintptr) uintptr {
				return uintptr(bumpCDPRef(this, -1))
			}),
			// Invoke(this, HRESULT errorCode, LPCWSTR returnObjectAsJson)
			syscall.NewCallback(func(_, _, _ uintptr) uintptr {
				return comSOK
			}),
		}
	})
}

func bumpCDPRef(ptr uintptr, delta int32) int32 {
	val, ok := cdpHandlers.Load(ptr)
	if !ok {
		return 0
	}
	h := val.(*cdpCompletionHandler)
	next := atomic.AddInt32(&h.refs, delta)
	if next <= 0 {
		cdpHandlers.Delete(ptr)
		return 0
	}
	return next
}

func newCDPHandler() uintptr {
	initCDPVtbl()
	h := &cdpCompletionHandler{
		vtbl: &cdpVtbl,
		refs: 1,
	}
	ptr := uintptr(unsafe.Pointer(h))
	cdpHandlers.Store(ptr, h)
	return ptr
}

// callWebView2CDPOnMain 必须在主线程 (mygo.RunOnMain) 调用：向 ICoreWebView2* 发送原生 Chromium CDP 指令
func callWebView2CDPOnMain(webviewPtr uintptr, method, paramsJSON string) {
	if webviewPtr == 0 {
		return
	}
	mUTF16, err1 := syscall.UTF16PtrFromString(method)
	pUTF16, err2 := syscall.UTF16PtrFromString(paramsJSON)
	if err1 != nil || err2 != nil {
		return
	}
	handlerPtr := newCDPHandler()
	defer bumpCDPRef(handlerPtr, -1)

	vtbl := *(*uintptr)(cdpNativePtr(webviewPtr))
	fn := *(*uintptr)(unsafe.Add(cdpNativePtr(vtbl), wvCallDevToolsProtocolMethod*int(unsafe.Sizeof(uintptr(0)))))
	_, _, _ = syscall.SyscallN(
		fn,
		webviewPtr,
		uintptr(unsafe.Pointer(mUTF16)),
		uintptr(unsafe.Pointer(pUTF16)),
		handlerPtr,
	)
	runtime.KeepAlive(mUTF16)
	runtime.KeepAlive(pUTF16)
}

type cdpTimezoneParams struct {
	TimezoneID string `json:"timezoneId"`
}

type cdpLocaleParams struct {
	Locale string `json:"locale"`
}

type cdpGeolocationParams struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Accuracy  float64 `json:"accuracy"`
}

type cdpUAMetadata struct {
	Brands          []BrandVersion `json:"brands"`
	FullVersionList []BrandVersion `json:"fullVersionList"`
	FullVersion     string         `json:"fullVersion"`
	Platform        string         `json:"platform"`
	PlatformVersion string         `json:"platformVersion"`
	Architecture    string         `json:"architecture"`
	Model           string         `json:"model"`
	Mobile          bool           `json:"mobile"`
	Bitness         string         `json:"bitness"`
	Wow64           bool           `json:"wow64"`
}

type cdpUserAgentParams struct {
	UserAgent      string         `json:"userAgent"`
	AcceptLanguage string         `json:"acceptLanguage"`
	Platform       string         `json:"platform"`
	Metadata       *cdpUAMetadata `json:"userAgentMetadata,omitempty"`
}

func marshalCDPPayloads(p Profile) (uaJSON, tzJSON, locJSON, geoJSON string) {
	tzBytes, _ := json.Marshal(cdpTimezoneParams{TimezoneID: p.Timezone})
	locBytes, _ := json.Marshal(cdpLocaleParams{Locale: p.Locale})
	geoBytes, _ := json.Marshal(cdpGeolocationParams{
		Latitude:  p.Latitude,
		Longitude: p.Longitude,
		Accuracy:  p.AccuracyMeters,
	})
	uaBytes, _ := json.Marshal(cdpUserAgentParams{
		UserAgent:      p.UserAgent,
		AcceptLanguage: p.AcceptLanguage,
		Platform:       p.Platform,
		Metadata: &cdpUAMetadata{
			Brands:          p.Brands,
			FullVersionList: p.FullVersionList,
			FullVersion:     p.ChromeFullVersion,
			Platform:        p.PlatformName,
			PlatformVersion: p.PlatformVersion,
			Architecture:    "x86",
			Model:           "",
			Mobile:          false,
			Bitness:         "64",
			Wow64:           false,
		},
	})
	return string(uaBytes), string(tzBytes), string(locBytes), string(geoBytes)
}

// ApplyCDPEmulationAndLoad 在 WebView2 控制器就绪当帧先完成 C++ 内核级时区/语种/Sec-CH-UA/地理坐标覆盖，再发起首跳导航，确保首包请求零指纹泄漏
func ApplyCDPEmulationAndLoad(wv *mygo.WebView, p Profile, initialURL string) {
	if wv == nil {
		return
	}
	uaJSON, tzJSON, locJSON, geoJSON := marshalCDPPayloads(p)
	go func() {
		if wv.IsDestroyed() {
			return
		}
		// 若 WebView2 异步控制器尚在创建中，借一次空 Eval 零轮询挂起至控制器就绪队列唤醒
		if wv.Page().NativeHandle() == 0 {
			_, _ = wv.Page().Eval("0")
		}
		if wv.IsDestroyed() {
			return
		}
		mygo.RunOnMain(func() {
			if wv.IsDestroyed() {
				return
			}
			if ptr := wv.Page().NativeHandle(); ptr != 0 {
				callWebView2CDPOnMain(ptr, "Emulation.setUserAgentOverride", uaJSON)
				callWebView2CDPOnMain(ptr, "Emulation.setTimezoneOverride", tzJSON)
				callWebView2CDPOnMain(ptr, "Emulation.setLocaleOverride", locJSON)
				callWebView2CDPOnMain(ptr, "Emulation.setGeolocationOverride", geoJSON)
			}
			if initialURL != "" {
				_ = wv.Page().LoadURL(initialURL)
			}
		})
	}()
}

// ApplyCDPEmulation 热更新已运行视图的 Chromium C++ 内核级时区、语种、HTTP Accept-Language、Sec-CH-UA 高熵头与地理坐标
func ApplyCDPEmulation(wv *mygo.WebView, p Profile) {
	ApplyCDPEmulationAndLoad(wv, p, "")
}

// EvalWithUserGesture 通过 Chromium 原生 CDP Runtime.evaluate (userGesture=true) 触发需要真实用户手势激活的页面控件（如未实现拖拽站点的 <input type="file"> 兜底选择）
func EvalWithUserGesture(wv *mygo.WebView, expression string) {
	if wv == nil || wv.IsDestroyed() || expression == "" {
		return
	}
	payload, err := json.Marshal(struct {
		Expression  string `json:"expression"`
		UserGesture bool   `json:"userGesture"`
	}{
		Expression:  expression,
		UserGesture: true,
	})
	if err != nil {
		return
	}
	pStr := string(payload)
	mygo.RunOnMain(func() {
		if wv.IsDestroyed() {
			return
		}
		if ptr := wv.Page().NativeHandle(); ptr != 0 {
			callWebView2CDPOnMain(ptr, "Runtime.evaluate", pStr)
		}
	})
}
