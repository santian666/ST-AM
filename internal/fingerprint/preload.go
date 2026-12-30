package fingerprint

import (
	"encoding/json"
)

type preloadConfigJSON struct {
	CanvasSeed uint32   `json:"cseed"`
	AudioSeed  uint32   `json:"aseed"`
	MediaSeed  uint32   `json:"mseed"`
	RectSeed   uint32   `json:"rseed"`
	Cores      int      `json:"cores"`
	MemGB      int      `json:"mem"`
	ScrW       int      `json:"sw"`
	ScrH       int      `json:"sh"`
	AvailW     int      `json:"aw"`
	AvailH     int      `json:"ah"`
	ColorDepth int      `json:"cd"`
	GLVendor   string   `json:"glv"`
	GLRenderer string   `json:"glr"`
	MicCnt     int      `json:"mics"`
	SpkCnt     int      `json:"spks"`
	CamCnt     int      `json:"cams"`
	Timezone   string   `json:"tz"`
	Locale     string   `json:"loc"`
	Languages  []string `json:"langs"`
	Lat        float64  `json:"lat"`
	Lng        float64  `json:"lng"`
	Acc        float64  `json:"acc"`
	WebRTCMode string   `json:"rtc"`
	HwIsolate  bool     `json:"hw"`
}

// BuildPreloadScript 生成在每个 Frame DocumentStart（早于页面任何脚本）执行的多维随机硬件指纹隔离脚本
func BuildPreloadScript(p Profile) string {
	cfg := preloadConfigJSON{
		CanvasSeed: p.Seed,
		AudioSeed:  p.AudioSeed,
		MediaSeed:  p.MediaSeed,
		RectSeed:   p.RectSeed,
		Cores:      p.HardwareConcurrency,
		MemGB:      p.DeviceMemoryGB,
		ScrW:       p.ScreenWidth,
		ScrH:       p.ScreenHeight,
		AvailW:     p.AvailWidth,
		AvailH:     p.AvailHeight,
		ColorDepth: p.ColorDepth,
		GLVendor:   p.WebGLVendor,
		GLRenderer: p.WebGLRenderer,
		MicCnt:     p.MediaMicCount,
		SpkCnt:     p.MediaSpeakerCount,
		CamCnt:     p.MediaCamCount,
		Timezone:   p.Timezone,
		Locale:     p.Locale,
		Languages:  p.Languages,
		Lat:        p.Latitude,
		Lng:        p.Longitude,
		Acc:        p.AccuracyMeters,
		WebRTCMode: p.WebRTCMode,
		HwIsolate:  p.HardwareIsolated,
	}
	raw, _ := json.Marshal(cfg)
	return "(" + jsFingerprintPreloadFn + ")(" + string(raw) + ");"
}

const jsFingerprintPreloadFn = `function(cfg){
	'use strict';
	try {
		// WeakMap 原生函数签名伪装：不向 window 或函数实例挂载任何额外可见属性，通过 Function.prototype.toString 原生检测
		var nativeStrMap = new WeakMap();
		var origFnToString = Function.prototype.toString;
		function markNative(fn, name) {
			try {
				if (name !== undefined) {
					Object.defineProperty(fn, 'name', { value: name, configurable: true });
				}
				nativeStrMap.set(fn, 'function ' + (name || '') + '() { [native code] }');
			} catch (_) {}
			return fn;
		}
		var cloakedToString = markNative(function toString() {
			if (typeof this === 'function' && nativeStrMap.has(this)) {
				return nativeStrMap.get(this);
			}
			return origFnToString.call(this);
		}, 'toString');
		Object.defineProperty(Function.prototype, 'toString', {
			value: cloakedToString,
			writable: true,
			enumerable: false,
			configurable: true
		});

		function defGetter(proto, prop, fn) {
			if (!proto) return;
			try {
				var getter = markNative(function() { return fn.call(this); }, 'get ' + prop);
				Object.defineProperty(proto, prop, {
					get: getter,
					enumerable: true,
					configurable: true
				});
			} catch (_) {}
		}

		// 0. 原生文件/视频/图片拖拽交互无损透传（消除宿主桥在 window 冒泡首顺位抢先 preventDefault 吞掉网页 drop/dragover 的冲突，并在末尾兜底阻止误跳本地 file://）
		if (typeof Event !== 'undefined' && Event.prototype && typeof Event.prototype.preventDefault === 'function') {
			var origPD = Event.prototype.preventDefault;
			var origWinAdd = window.addEventListener;
			var origWinRem = window.removeEventListener;
			var pastHostBridge = new WeakSet();
			var lastDropHandled = false;
			var lastDropSeq = 0;

			Event.prototype.preventDefault = markNative(function preventDefault() {
				if ((this.type === 'dragover' || this.type === 'drop') && this.currentTarget === window && this.eventPhase === 3 && !pastHostBridge.has(this)) {
					return;
				}
				if (this.type === 'drop') {
					lastDropHandled = true;
				}
				return origPD.apply(this, arguments);
			}, 'preventDefault');

			var onCapDropReset = function() {
				lastDropHandled = false;
				lastDropSeq++;
			};
			var onAfterHostBridge = function(ev) {
				pastHostBridge.add(ev);
			};
			var onTailFileDropGuard = function(ev) {
				if (!ev || ev.defaultPrevented) return;
				var dt = ev.dataTransfer;
				var types = dt && dt.types;
				if (!types) return;
				for (var ti = 0; ti < types.length; ti++) {
					if (types[ti] === 'Files') {
						origPD.call(ev);
						break;
					}
				}
			};

			if (typeof origWinAdd === 'function' && typeof origWinRem === 'function') {
				origWinAdd.call(window, 'drop', onCapDropReset, true);
				origWinAdd.call(window, 'dragover', onAfterHostBridge, false);
				origWinAdd.call(window, 'drop', onAfterHostBridge, false);
				origWinAdd.call(window, 'dragover', onTailFileDropGuard, false);
				origWinAdd.call(window, 'drop', onTailFileDropGuard, false);

				window.addEventListener = markNative(function addEventListener(type, listener, options) {
					var ret = origWinAdd.apply(this, arguments);
					var isCap = options === true || (options && typeof options === 'object' && !!options.capture);
					if ((type === 'dragover' || type === 'drop') && !isCap && listener !== onTailFileDropGuard && listener !== onAfterHostBridge) {
						try {
							origWinRem.call(window, type, onTailFileDropGuard, false);
							origWinAdd.call(window, type, onTailFileDropGuard, false);
						} catch (_) {}
					}
					return ret;
				}, 'addEventListener');
			}

			try {
				Object.defineProperty(window, '__stQueryDropStatus', {
					value: function() {
						var inputs = document.querySelectorAll('input[type="file"]:not([disabled])');
						return JSON.stringify({
							handled: lastDropHandled,
							seq: lastDropSeq,
							fileInputs: inputs.length
						});
					},
					writable: false,
					enumerable: false,
					configurable: true
				});
			} catch (_) {}
		}

		// 1. 去自动化痕迹与每账号独立 CPU 核心数 / 物理内存 / 语言隔离
		var navProto = (typeof Navigator !== 'undefined' && Navigator.prototype) || Object.getPrototypeOf(navigator);
		defGetter(navProto, 'webdriver', function() { return false; });
		defGetter(navProto, 'platform', function() { return 'Win32'; });
		if (cfg.hw) {
			defGetter(navProto, 'hardwareConcurrency', function() { return cfg.cores; });
			defGetter(navProto, 'deviceMemory', function() { return cfg.mem; });
			defGetter(navProto, 'maxTouchPoints', function() { return 0; });
		}
		if (cfg.langs && cfg.langs.length > 0) {
			var frozenLangs = Object.freeze(cfg.langs.slice());
			defGetter(navProto, 'language', function() { return frozenLangs[0]; });
			defGetter(navProto, 'languages', function() { return frozenLangs; });
		}

		// 2. 每账号独立桌面屏幕物理规格隔离
		if (cfg.hw && typeof Screen !== 'undefined' && Screen.prototype) {
			var sp = Screen.prototype;
			defGetter(sp, 'width', function() { return cfg.sw; });
			defGetter(sp, 'height', function() { return cfg.sh; });
			defGetter(sp, 'availWidth', function() { return cfg.aw; });
			defGetter(sp, 'availHeight', function() { return cfg.ah; });
			defGetter(sp, 'colorDepth', function() { return cfg.cd; });
			defGetter(sp, 'pixelDepth', function() { return cfg.cd; });
		}

		// 3. WebRTC 真实局域网/公网 IP 防泄漏
		var privIPRe = /(\b(?:10\.\d{1,3}\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[0-1])\.\d{1,3}\.\d{1,3}|169\.254\.\d{1,3}\.\d{1,3}|[a-f0-9-]{8,}\.local|fe80:[0-9a-f:]+)\b)/i;
		if (cfg.rtc === 'disabled') {
			var rtcProps = ['RTCPeerConnection', 'webkitRTCPeerConnection', 'mozRTCPeerConnection', 'RTCDataChannel', 'RTCSessionDescription', 'RTCIceCandidate'];
			for (var r = 0; r < rtcProps.length; r++) {
				try {
					if (rtcProps[r] in window) {
						Object.defineProperty(window, rtcProps[r], { value: undefined, writable: false, configurable: true });
					}
				} catch (_) {}
			}
		} else if (typeof window.RTCPeerConnection === 'function') {
			var OrigRTC = window.RTCPeerConnection;
			var SafeRTC = markNative(function RTCPeerConnection(rtcCfg, constraints) {
				var cleanCfg = rtcCfg ? Object.assign({}, rtcCfg) : {};
				cleanCfg.iceTransportPolicy = cleanCfg.iceTransportPolicy || 'all';
				var pc = new OrigRTC(cleanCfg, constraints);
				var origAddEL = pc.addEventListener.bind(pc);
				pc.addEventListener = markNative(function addEventListener(type, listener, opts) {
					if (type === 'icecandidate' && typeof listener === 'function') {
						var wrapped = function(ev) {
							if (ev && ev.candidate && ev.candidate.candidate && privIPRe.test(ev.candidate.candidate)) {
								return;
							}
							return listener.call(this, ev);
						};
						return origAddEL(type, wrapped, opts);
					}
					return origAddEL(type, listener, opts);
				}, 'addEventListener');
				var userOnIce = null;
				Object.defineProperty(pc, 'onicecandidate', {
					get: markNative(function() { return userOnIce; }, 'get onicecandidate'),
					set: markNative(function(fn) {
						userOnIce = fn;
						origAddEL('icecandidate', function(ev) {
							if (typeof userOnIce === 'function') {
								if (ev && ev.candidate && ev.candidate.candidate && privIPRe.test(ev.candidate.candidate)) {
									return;
								}
								userOnIce.call(pc, ev);
							}
						});
					}, 'set onicecandidate'),
					configurable: true,
					enumerable: true
				});
				return pc;
			}, 'RTCPeerConnection');
			SafeRTC.prototype = OrigRTC.prototype;
			Object.setPrototypeOf(SafeRTC, OrigRTC);
			window.RTCPeerConnection = SafeRTC;
			if ('webkitRTCPeerConnection' in window) {
				window.webkitRTCPeerConnection = SafeRTC;
			}
		}

		if (!cfg.hw) return;

		// 4. WebGL 1 & WebGL 2 独立随机显卡 Vendor / Renderer 与着色器精度特征隔离
		var cSeed = (cfg.cseed >>> 0) || 0x9E3779B9;
		var aSeed = (cfg.aseed >>> 0) || 0x85EBCA6B;
		var mSeed = (cfg.mseed >>> 0) || 0xC2B2AE35;
		var rSeed = (cfg.rseed >>> 0) || 0x27D4EB2F;

		function patchWebGL(ctxProto) {
			if (!ctxProto || typeof ctxProto.getParameter !== 'function') return;
			var origGetParam = ctxProto.getParameter;
			ctxProto.getParameter = markNative(function getParameter(param) {
				if (param === 37445) return cfg.glv; // UNMASKED_VENDOR_WEBGL
				if (param === 37446) return cfg.glr; // UNMASKED_RENDERER_WEBGL
				return origGetParam.apply(this, arguments);
			}, 'getParameter');
		}
		if (typeof WebGLRenderingContext !== 'undefined') patchWebGL(WebGLRenderingContext.prototype);
		if (typeof WebGL2RenderingContext !== 'undefined') patchWebGL(WebGL2RenderingContext.prototype);

		// 5. Canvas 2D 独立随机微噪点（getImageData / toDataURL / toBlob 三路哈希完全一致，异账号 100% 不同）
		function xorshift32(state) {
			var x = state >>> 0;
			x ^= (x << 13) >>> 0;
			x ^= (x >>> 17) >>> 0;
			x ^= (x << 5) >>> 0;
			return (x >>> 0) || 1;
		}
		function applyCanvasSalt(imgData) {
			if (!imgData || !imgData.data || imgData.width < 16 || imgData.height < 16) return imgData;
			var d = imgData.data;
			var len = d.length;
			var totalPx = imgData.width * imgData.height;
			var st = cSeed;
			for (var k = 0; k < 8; k++) {
				st = xorshift32(st + k * 0x9E37);
				var pxIdx = (st % totalPx) * 4;
				if (pxIdx + 2 < len) {
					var chan = (st >>> 3) % 3;
					var delta = ((st & 2) === 0) ? 1 : -1;
					var v = d[pxIdx + chan] + delta;
					if (v < 0) v = 1;
					else if (v > 255) v = 254;
					d[pxIdx + chan] = v;
				}
			}
			return imgData;
		}
		var origGetImageData = (typeof CanvasRenderingContext2D !== 'undefined' && CanvasRenderingContext2D.prototype)
			? CanvasRenderingContext2D.prototype.getImageData
			: null;
		if (origGetImageData) {
			CanvasRenderingContext2D.prototype.getImageData = markNative(function getImageData(sx, sy, sw, sh) {
				var res = origGetImageData.apply(this, arguments);
				try { applyCanvasSalt(res); } catch (_) {}
				return res;
			}, 'getImageData');
		}
		function makeSaltedCanvasClone(srcCanvas) {
			if (!origGetImageData || srcCanvas.width < 16 || srcCanvas.height < 16) return null;
			var ctx2d = srcCanvas.getContext('2d');
			if (!ctx2d) return null;
			var clone = document.createElement('canvas');
			clone.width = srcCanvas.width;
			clone.height = srcCanvas.height;
			var cctx = clone.getContext('2d');
			cctx.drawImage(srcCanvas, 0, 0);
			var idata = origGetImageData.call(cctx, 0, 0, clone.width, clone.height);
			applyCanvasSalt(idata);
			cctx.putImageData(idata, 0, 0);
			return clone;
		}
		if (typeof HTMLCanvasElement !== 'undefined' && HTMLCanvasElement.prototype) {
			var origToDataURL = HTMLCanvasElement.prototype.toDataURL;
			if (typeof origToDataURL === 'function') {
				HTMLCanvasElement.prototype.toDataURL = markNative(function toDataURL() {
					try {
						var clone = makeSaltedCanvasClone(this);
						if (clone) return origToDataURL.apply(clone, arguments);
					} catch (_) {}
					return origToDataURL.apply(this, arguments);
				}, 'toDataURL');
			}
			var origToBlob = HTMLCanvasElement.prototype.toBlob;
			if (typeof origToBlob === 'function') {
				HTMLCanvasElement.prototype.toBlob = markNative(function toBlob() {
					try {
						var clone = makeSaltedCanvasClone(this);
						if (clone) return origToBlob.apply(clone, arguments);
					} catch (_) {}
					return origToBlob.apply(this, arguments);
				}, 'toBlob');
			}
		}

		// 6. AudioContext 声卡浮点指纹独立随机隔离（覆盖 AudioBuffer + AnalyserNode）
		var saltedAudioBuffers = new WeakSet();
		var audioBaseDelta = (((aSeed & 0xFFFF) - 32768) || 137) * 1e-10;
		var audioStep = 23 + (aSeed % 29);
		if (typeof AudioBuffer !== 'undefined' && AudioBuffer.prototype && typeof AudioBuffer.prototype.getChannelData === 'function') {
			var origGetChannelData = AudioBuffer.prototype.getChannelData;
			AudioBuffer.prototype.getChannelData = markNative(function getChannelData() {
				var arr = origGetChannelData.apply(this, arguments);
				if (arr && arr.length >= 64 && !saltedAudioBuffers.has(arr)) {
					try {
						saltedAudioBuffers.add(arr);
						for (var i = 0; i < arr.length; i += audioStep) {
							arr[i] = arr[i] + audioBaseDelta * ((i % 7) - 3 || 1);
						}
					} catch (_) {}
				}
				return arr;
			}, 'getChannelData');
		}
		if (typeof AnalyserNode !== 'undefined' && AnalyserNode.prototype && typeof AnalyserNode.prototype.getFloatFrequencyData === 'function') {
			var origGetFreq = AnalyserNode.prototype.getFloatFrequencyData;
			AnalyserNode.prototype.getFloatFrequencyData = markNative(function getFloatFrequencyData(array) {
				var ret = origGetFreq.apply(this, arguments);
				if (array && array.length >= 32) {
					for (var i = 0; i < array.length; i += audioStep) {
						array[i] = array[i] + audioBaseDelta * 1e3;
					}
				}
				return ret;
			}, 'getFloatFrequencyData');
		}

		// 7. 媒体硬件设备独立随机拓扑与 64 位十六进制 GUID 隔离
		function makeHex64(tagNum) {
			var out = '';
			var cur = xorshift32(mSeed ^ (tagNum * 0x85EBCA6B));
			for (var i = 0; i < 8; i++) {
				cur = xorshift32(cur + i * 0x27D4);
				out += (cur >>> 0).toString(16).padStart(8, '0');
			}
			return out;
		}
		if (navigator.mediaDevices && typeof navigator.mediaDevices.enumerateDevices === 'function') {
			var synthDevices = [];
			var grpAudio = makeHex64(101);
			var grpVideo = makeHex64(202);
			var micN = cfg.mics > 0 ? cfg.mics : 1;
			var spkN = cfg.spks > 0 ? cfg.spks : 1;
			var camN = cfg.cams >= 0 ? cfg.cams : 1;
			for (var mi = 0; mi < micN; mi++) {
				synthDevices.push({ deviceId: mi === 0 ? 'default' : makeHex64(10 + mi), kind: 'audioinput', label: '', groupId: grpAudio });
			}
			for (var ci = 0; ci < camN; ci++) {
				synthDevices.push({ deviceId: makeHex64(30 + ci), kind: 'videoinput', label: '', groupId: grpVideo });
			}
			for (var si = 0; si < spkN; si++) {
				synthDevices.push({ deviceId: si === 0 ? 'default' : makeHex64(50 + si), kind: 'audiooutput', label: '', groupId: grpAudio });
			}
			navigator.mediaDevices.enumerateDevices = markNative(function enumerateDevices() {
				return Promise.resolve(synthDevices.map(function(d) {
					return {
						deviceId: d.deviceId,
						kind: d.kind,
						label: d.label,
						groupId: d.groupId,
						toJSON: markNative(function toJSON() {
							return { deviceId: d.deviceId, kind: d.kind, label: d.label, groupId: d.groupId };
						}, 'toJSON')
					};
				}));
			}, 'enumerateDevices');
		}

		// 8. ClientRects / 字体度量亚像素独立微偏移（1e-5 px 级别，肉眼与网页排版零影响，彻底阻断跨账号字体边框指纹关联）
		if (typeof Element !== 'undefined' && Element.prototype && typeof Element.prototype.getBoundingClientRect === 'function' && typeof DOMRect === 'function') {
			var origGBCR = Element.prototype.getBoundingClientRect;
			var rectJitterW = (((rSeed & 0x3FF) - 512) || 73) * 1e-6;
			var rectJitterH = ((((rSeed >>> 10) & 0x3FF) - 512) || -59) * 1e-6;
			Element.prototype.getBoundingClientRect = markNative(function getBoundingClientRect() {
				var r = origGBCR.apply(this, arguments);
				if (!r || (r.width === 0 && r.height === 0)) return r;
				return new DOMRect(r.x, r.y, r.width + rectJitterW, r.height + rectJitterH);
			}, 'getBoundingClientRect');
		}
	} catch (_) {}
}`
