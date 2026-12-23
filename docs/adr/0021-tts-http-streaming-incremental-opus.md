# TTS 采用 HTTP 流式读取并增量编码 Opus

TTS 客户端按 HTTP 响应体分块读取 PCM（OpenAI 兼容 `/audio/speech` 默认音频流），每收到一块即经流式线性重采样到 48kHz，并按 20ms 帧增量编码为 Opus 逐包下发；不足一帧的尾部在流结束时补齐。相比整段合成后下发，首个 Opus 包可在服务商仍持续输出音频时到达 UI，降低首字延迟；barge-in 仍通过取消 context 立即中止读取与下发。ADR 0015 的「首版整段合成」由此升级为流式实现。
