# 无 WebCodecs 浏览器采用 48kHz PCM 回退通道路由

UI 检测 `AudioEncoder` / `AudioDecoder` / `AudioData` / `EncodedAudioChunk`；缺失时（例如 Safari 14.1–18）WebSocket 连接携带 `?audio=pcm`，Core 为该连接启用 PCM 模式，其余连接默认保持 Opus。页面查询参数 `?audio=pcm` / `?audio=opus` 可强制覆盖检测结果，便于测试与排障。

PCM 回退固定线格式为 48kHz 单声道 S16LE：UI 用 AudioWorklet 采集并每 20ms 上行 960 样本（1920 字节），Core 以流式线性重采样转到 `vad.sample_rate` 后复用既有 VAD、ASR、WAV 与存储管线；下行 Core 将 TTS PCM 增量重采样到 48kHz 直接下发原始字节，UI 用 Web Audio 调度播放。barge-in 仍由 Core 编排，UI 停止已调度音源。该方案只依赖 Web Audio + AudioWorklet（Chrome 74+、Firefox 61+、Safari 14.1+），不引入 WASM 或 CGO；采集 worklet 输出接到 `destination` 以保证浏览器持续拉取 `process()`。
