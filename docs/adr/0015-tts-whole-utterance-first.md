# TTS 首版整段合成，流式作为后续增强

标准 OpenAI 兼容协议下 TTS 整段返回是常态：openai-go 的 `Speech.New` 没有流式便捷方法，仅 `gpt-4o-mini-tts` 等少数端点支持 `stream_format: sse` 流式音频，`tts-1`/`tts-1-hd` 不支持。首版选择整段合成（`ResponseFormat` 选 `pcm`，与上行 16-bit PCM 管线对齐），兼容面最广、实现简单；TTS 真流式（SSE 音频流）作为后续增强，不改变 Core 的语音编排契约。ADR 0008 的「TTS 流式」由此细化为分阶段落地。
