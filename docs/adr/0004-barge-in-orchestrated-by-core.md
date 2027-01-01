# 打断由 Core 进程统一编排

新版页面默认协商[起音保护与短句限量](0048-duplex-playback.md)。未协商的连接和原有基线命令沿用下文规则。

实时打断（barge-in）由 Core 统一编排：UI 持续上行麦克风音频帧，Core 内 VAD 检测到人声即向 UI 下发停止播放指令并停掉 TTS，该音频帧随后进入 ASR，UI 只负责渲染。VAD 本地内嵌于 Core，单源逻辑、数据流干净，本地 WebSocket 往返延迟足够低，避免双端 VAD 重复与不一致。
