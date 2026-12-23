# ainterview

运行在本机的实时双工 AI 面试机。像语音助手一样可随时打断地与 AI 实时对话，可将功能约束到强化面试用途；对话转录文本与音频被持久化，供后续面试评分与数据分析。

## 架构

- **Core 进程**（`core/`，Golang）：常驻服务端，承载音频管线、模型路由、会话状态与数据持久化。
- **UI 进程**（`ui/`，React + Vite + TanStack + Biome）：浏览器 Web 应用，负责与用户交互，通过 WebSocket 双工通道与 Core 通信。

设计决策与领域术语见 `docs/adr/` 与 `GLOSSARY.md`。实现规格见 GitHub issue #1。

## 运行

### Core 进程

```bash
cd core
go run ./cmd/core
# 默认监听 127.0.0.1:8787，可用 CORE_ADDR 覆盖
```

健康检查：`curl http://127.0.0.1:8787/healthz`

### 配置

Core 启动时读取 `config.yaml`（可用 `CORE_CONFIG` 指定路径），示例见 `core/config.example.yaml`，包含 `llm`、`asr`、`tts`、`vad`、`interview` 段。四类模型均走 OpenAI 兼容协议，敏感项可用环境变量覆盖：`LLM_API_KEY`、`ASR_API_KEY`、`TTS_API_KEY`（以及对应的 `*_BASE_URL`、`*_MODEL`）。

语音链路：上行 PCM 经 VAD 判停 → ASR 整句转录（PCM 封装为 WAV）→ LLM 流式回复 → TTS 合成 PCM 下行播放；`chat.send` 文本输入复用同一 LLM + TTS 响应链路。

### UI 进程

```bash
pnpm install
cd ui
pnpm dev
# 默认 http://localhost:5173，/healthz 代理到 Core
```

UI 通过 Vite 代理将 `/healthz` 转发到 Core，用于在界面展示 Core 连接状态。
