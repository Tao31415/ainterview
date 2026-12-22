# Core 与 UI 之间采用 WebSocket 双工传输

实时双工 AI 面试机需要双向低延迟音频（麦克风上行、TTS 下行）以及流式 LLM 事件和控制命令。opencode 使用的 HTTP+SSE 只能服务器→客户端单向推送，无法承载双向音频，因此采用 WebSocket 作为 Core 与 UI 之间的主传输通道，音频、事件、命令共用一条双工连接。本地运行场景下 WebSocket 延迟足够且实现简单，首版不引入 WebRTC 的 STUN/TURN 与信令复杂度。
