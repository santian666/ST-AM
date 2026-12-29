# ST多账号管理 (ST-AM)

基于 **纯 Go + 原生 GPU 绘制 (`mygo/ui`) + 独立隔离 Chromium 内核** 构建的轻量级多平台 AI 账号独立环境与代理池桌面管理工具。体积小、启动快、低配电脑流畅，零 Node.js / Electron 依赖。

## 核心特性

- **多平台独立隔离环境**：内置 Muse · Meta、ChatGPT、Claude、Gemini、Grok、DeepSeek、豆包、Manus 等平台并支持自定义任意站点；每个账号拥有完全独立的 Cookie / Storage / IndexedDB 存储目录，互不串号。
- **每账号真随机多维硬件指纹（Chromium C++ CDP 内核级）**：
  - 每个账号创建时通过 `crypto/rand` 独立生成 96-bit 真随机指纹种子并持久化，随机分配互不相同的显卡（28 款真实桌面显卡 ANGLE D3D11）、Chrome 版本（129~136）、CPU 线程与内存容量、物理屏幕分辨率、Canvas 2D、AudioContext 声卡频谱、媒体设备 GUID 与 DOMRect 亚像素特征；
  - 首包导航前直接通过原生 C++ DevTools Protocol 自动按代理出口 IP 匹配国家与城市的真实 **IANA 时区、浏览器语种、`Accept-Language`、`Sec-CH-UA*` 高熵头与城市经纬度**；
  - 内核级禁用 QUIC 与非代理 UDP（或彻底禁用 WebRTC），支持**代理异常阻断直连**，严防真实宽带 IP 泄漏。
- **静态 / 动态住宅代理池与极速网桥**：
  - 支持批量导入 `socks5` / `http` / `https` 静态独享 IP 与动态粘性住宅网关（自动解析 `{session}` / `{account}` 粘性会话模板）；
  - 内置 SOCKS5 预握手认证连接池，大幅压缩跨洋代理首屏加载耗时；未导入代理时自动走本机直连。
- **状态驱动高并发自动填邮与接码登录**：支持 `邮箱----接码API` 批量创建（可选「只创建」或「创建并自动登录」），支持 1~20 页面动态并发登录与登录期间 0ms 无感切换会话。
- **实时使用额度监控与无损会话归档**：自动跟踪账号已用百分比与重置时间；额度用尽账号支持一键**归档隐藏**（不退出登录、不清除 Cookie），随时可无损还原继续对话。
- **低配电脑省内存流畅优化**：首次启动自动识别低内存 / 老款少核 CPU 硬件，通过 `ICoreWebView2_19` 动态压缩后台闲置会话内存占用（节省 40%~60% 内存）并支持闲置自动休眠。

## 编译与打包

环境要求：Windows 10/11 (x64)、Go 1.24+、NSIS 3.x（可选，用于制作安装包）。

```powershell
# 编译单文件原生桌面主程序
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags="-s -w -H windowsgui" -o "ST多账号管理.exe" .

# 生成 Windows 安装包（需安装 NSIS）
makensis /INPUTCHARSET UTF8 /V2 installer\setup.nsi
```
