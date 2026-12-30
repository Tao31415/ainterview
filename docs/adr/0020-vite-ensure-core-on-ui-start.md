# UI 启动时由 Vite 自动发现并拉起 Core

浏览器无法自行拉起本机进程。首个实现由 UI 的开发服务器（Vite 插件）承担 opencode Ensure 模式：启动时探测 Core `/healthz`，已运行则复用，未运行则以 `go run ./cmd/core` 拉起并等待健康检查通过；Vite 退出时终止其拉起的 Core。可用 `CORE_TARGET`/`CORE_ADDR` 指定目标地址、`CORE_BIN` 指定预编译的 Core 二进制。

## 源码入口与安装版并行使用

[安装版](0046-macos-launcher.md)由本机启动器管理。源码入口使用同一个函数为健康检查和 Vite 代理解析地址，依次取显式的 `CORE_TARGET`、带有 `http://` 前缀的 `CORE_ADDR` 和默认地址。双工通道对应使用 `ws://` 或 `wss://`。应为两套资料选择不同的端口，避免源码 UI 连到安装版。

Vite 在等待 Core 就绪前注册退出清理。启动被打断时也要终止自己拉起的进程组。复用已有 Core 的另一个 Vite 退出时保留原进程。见[切片 46 复测](../roadmap.md#切片-46-安装版完整练习与源码入口)。
