# LLM/ASR/TTS 采用 OpenAI 兼容协议统一，VAD 本地内嵌

各模型服务商协议不一：LLM 的 OpenAI 兼容已是事实标准且最成熟，ASR/TTS 的兼容支持明显更弱（仅 OpenAI/Groq、OpenAI/Azure 走该协议），VAD 几乎没有 OpenAI 兼容层。因此以 OpenAI 兼容协议作为 LLM/ASR/TTS 的统一接口，云端与本地均尽量暴露 OpenAI 端点，非 OpenAI 厂商（Anthropic、ElevenLabs、Deepgram 等）经独立适配层接入；VAD 作为本地信号处理组件内嵌于 Core，不作为网络服务商。这样 Core 内部只面对一套统一接口，切换服务商成本最低。
