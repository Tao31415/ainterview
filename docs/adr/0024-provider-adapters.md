# Provider 适配层与内置原生厂商适配器

Core 的语音与对话管线只依赖统一的 `LLM`、`ASR`、`TTS` 接口（TTS 可选实现 `StreamingTTS`），由 `model.ProviderRegistry` 按配置中的 `provider` 选择具体协议实现。除 `openai` / `openai-compatible` 外，内置三家原生适配器：

- `llm.provider: anthropic`：调用 Anthropic Messages API（`POST /v1/messages`，`x-api-key` + `anthropic-version`），将 SSE `content_block_delta` 的 `text_delta` 翻译为统一文本增量；必须配置 `model`。
- `asr.provider: deepgram`：将 Core 已封装的 WAV 直接提交 Deepgram 预录音频接口（`POST /v1/listen`，`Authorization: Token <key>`），取首声道最佳转录；`model` 缺省为 `nova-3`。
- `tts.provider: elevenlabs`：调用 `POST /v1/text-to-speech/{voice_id}`，以 `output_format=pcm_<sample_rate>` 请求原始 16-bit PCM 并流式转发响应体；`voice` 必须是 voice id，`model` 缺省为 `eleven_multilingual_v2`，支持 16000/22050/24000/44100/48000 Hz。

`base_url` 可省略（使用各家官方默认地址），也可带或不带尾部 `/v1`。`PUT /config` 在落盘前构造新适配器；未知 provider 或缺失必填字段返回 400 且不改变运行时与配置文件。启动时若配置无法构造适配器则 fail fast。新增厂商只需注册对应 Factory，不影响传输与音频管线。
