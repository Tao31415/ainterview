# 配置通过 `PUT /config` 热更新并持久化

Core 启动时构建 `coreApp` 持有当前配置与 `transport.Server`；`PUT /config` 接收完整配置（API Key 留空表示保持原值），校验 VAD 采样率与 TTS `format=pcm`/采样率，写入 `config.yaml`（0600），并重建 LLM/ASR/TTS 客户端、评分器与 WebSocket Server（复用同一会话与存储），无需重启 Core。新连接使用新配置；UI 保存后自动刷新页面重新连接，活跃会话经 `session.snapshot` 恢复。旧连接在断开前仍使用旧配置。
