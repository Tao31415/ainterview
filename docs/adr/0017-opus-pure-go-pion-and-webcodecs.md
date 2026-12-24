# Opus 编解码采用纯 Go pion/opus 与浏览器 WebCodecs

UI↔Core 的音频采用 Opus：48kHz 单声道、20ms 帧、24kbps，每个裸 Opus 包作为一个二进制 WebSocket 帧。Core 侧使用纯 Go 的 `pion/opus`（含编码/解码，无 CGO、无系统 libopus 依赖），避免 macOS 不预装 libopus 与交叉编译问题；上行 Opus 解码为 16kHz PCM 供 VAD、ASR WAV 与 `.pcm` 存储使用，下行 TTS PCM 按 `tts.sample_rate`（默认 24kHz）线性重采样到 48kHz 后编码。浏览器侧使用 WebCodecs `AudioEncoder`/`AudioDecoder` 直接收发裸 Opus 包，避免 MediaRecorder 的容器拆包；要求 Chrome/Edge/Firefox 130+ 或 Safari 26+。ADR 0011 的 Opus 传输由此落地；无 WebCodecs 浏览器的 48kHz PCM 回退见 ADR 0025。
