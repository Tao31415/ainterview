# UI 启动时由 Vite 自动发现并拉起 Core

浏览器无法自行拉起本机进程。首个实现由 UI 的开发服务器（Vite 插件）承担 opencode Ensure 模式：启动时探测 Core `/healthz`，已运行则复用，未运行则以 `go run ./cmd/core` 拉起并等待健康检查通过；Vite 退出时终止其拉起的 Core。可用 `CORE_TARGET`/`CORE_ADDR` 指定目标地址、`CORE_BIN` 指定预编译的 Core 二进制。生产形态的本地启动器可复用同一 Ensure 逻辑。
