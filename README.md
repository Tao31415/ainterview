# ainterview

运行在本机的实时双工 AI 面试机。像语音助手一样可随时打断地与 AI 实时对话，可将功能约束到强化面试用途；对话转录文本与音频被持久化，供后续面试评分与数据分析。

## 架构

- **Core 进程**（`core/`，Golang）：常驻服务端，承载音频管线、模型路由、会话状态与数据持久化。
- **UI 进程**（`ui/`，React + Vite + TanStack + Biome）：浏览器 Web 应用，负责与用户交互，通过 WebSocket 双工通道与 Core 通信。

首版实现见 [GitHub Issue #1](https://github.com/Tao31415/ainterview/issues/1) 和[首版核对记录](docs/roadmap-baseline.md)。后续阶段的优先级见[开发路线图](docs/roadmap.md)，用户故事、切片与验收条件见 [M1–M6 实现规格](docs/roadmap-spec.md)（[Issue #24](https://github.com/Tao31415/ainterview/issues/24)）。

另见[领域术语](GLOSSARY.md)、[架构决策](docs/adr/)与 [Provider 适配层设计](docs/adr/0024-provider-adapters.md)。

## 运行

### Core 进程

```bash
cd core
go run ./cmd/core
# 默认监听 127.0.0.1:8787，可用 CORE_ADDR 覆盖
```

健康检查：`curl http://127.0.0.1:8787/healthz`

### 配置

Core 启动时读取 `config.yaml`（可用 `CORE_CONFIG` 指定路径），示例见 `core/config.example.yaml`，包含 `llm`、`asr`、`tts`、`vad`、`interview` 段。模型层通过统一接口接入 OpenAI 兼容协议与内置原生适配器，敏感项可用环境变量覆盖：`LLM_API_KEY`、`ASR_API_KEY`、`TTS_API_KEY`（以及对应的 `*_BASE_URL`、`*_MODEL`）。

| 模型段 | `provider` | 协议与必填项 |
|---|---|---|
| LLM | `openai`、`openai-compatible` | OpenAI `/chat/completions` 流式协议 |
| LLM | `anthropic` | Anthropic `/v1/messages` SSE；`model` 必填 |
| ASR | `openai`、`openai-compatible` | OpenAI `/audio/transcriptions`（WAV） |
| ASR | `deepgram` | Deepgram `/v1/listen`（WAV）；`model` 缺省 `nova-3` |
| TTS | `openai`、`openai-compatible` | OpenAI `/audio/speech`（PCM 流） |
| TTS | `elevenlabs` | ElevenLabs `/v1/text-to-speech/{voice_id}`（PCM 流）；`voice` 填 voice id，`sample_rate` 支持 16000/22050/24000/44100/48000 |

原生适配器的 `base_url` 可省略使用官方默认地址，也可填写自定义网关；带或不带尾部 `/v1` 均可。切换 provider 时请同步更换对应的 `model` / `voice` / `api_key`。

UI 的配置面板可编辑以上全部模型段与面试约束：API Key 留空保持不变；保存后写入 `config.yaml` 并热重建 Core 运行时，页面自动刷新应用新配置（Core 无需重启）。

### 首次打开与练习前检查

没有 `config.yaml` 时，直接打开 UI 就能编辑配置。题目库和评分维度可以先留空，也可以添加后一起保存。保存失败时，当前连接和新连接仍使用之前的配置。保存成功后页面刷新，模型状态回到「待检查」。

1. **先试文字练习。** 在「对话生成」里填模型名称。本机兼容服务需填 Base URL，使用服务商默认地址时填 API Key。地址应为 HTTP 或 HTTPS，不含账号、查询参数或片段。如指定端口，请使用 1–65535。保存后点击「对话生成」旁的「检查」。通过后即可开始会话，拒绝麦克风权限也能输入文字、接收回复和查看历史。
2. **需要语音时**，配置语音识别和语音合成，保存后逐项检查。麦克风检查会请求授权并立即释放设备，不上传录音。播放检查会发出短提示音，请自行确认能听到。全部检查通过后，在会话中点击「开启麦克风」。
3. **某一项失败时**，可按提示修复权限、服务地址、模型或凭据后重试。若合成提示 PCM 格式有误，请确认服务返回裸 PCM，网关没有将音频转为 MP3 或封装成 WAV。检查使用当前连接已加载的配置，编辑后请先保存。Core 在线仅说明进程可响应，页面不会自动调用模型。

点击模型检查可能产生服务商费用。Core 通过双工通道接收 `provider.check`，按 `kind`（`llm`、`asr` 或 `tts`）使用固定短句或 1 秒静音 WAV 检查对应服务，最多等待 10 秒，通过 `provider.result` 返回结果。静音允许返回空转录。检查不读取练习内容，不创建会话，不进入转录或评分。检查通过不能证明识别质量或扬声器实际音量。

### 开始和结束会话

先点击「开始会话」，收到 Core 的确认后再开启麦克风或发送文字。空闲时不接收练习输入；同一场只有一个控制页，重复开始会返回原会话编号并保留已显示的发言，其他页面显示「只读」并可查看历史，不能发言或结束。控制页断开后，其他页面可点击「开始会话」找回同一场。连续说两段时，第二次开口会打断面试官，前一段识别仍会继续。转录和文字补充按发言顺序显示，文字在收到 `chat.accepted` 后出现。

点击「结束会话」会立即停麦、停播，面试官停止追问。Core 会把已收到但尚未判停的语音送去识别，并等待正在识别的发言。等待上限是首次收到结束请求后的 **5 秒**。页面显示待识别段数和剩余时间。收尾时不能发言或另开一场，刷新、重连和重复结束都不会延长等待。

- 识别按发言顺序保存。超时、识别失败、没有识别到文字或 Core 重启导致的缺失，会在本场和历史详情中标出原因。段号从点击结束时仍在等待保存的第一条输入开始，包含排在语音后面的文字补充。
- 如果显示「收尾尚未保存」，请检查本机存储空间和数据库占用情况，再点「重试保存」。保存成功后可以立即开始下一场，无需等待评分。下一场需重新开启麦克风。
- 收尾期间，Core 在数据目录的 `audio/` 下暂存仅当前用户可读的 `<会话编号>.finalizing.json`。该文件可能包含待保存的发言文字。请保留它和数据库，保存完成后 Core 会清理它。如果存储空间耗尽到无法写入恢复文件，请保持 Core 运行，释放空间后重试。

语音链路：默认由浏览器以 WebCodecs 将麦克风编码为 Opus（48kHz 单声道、20ms 帧、24kbps）上行，Core 解码为 16kHz PCM 后经 VAD 判停 → ASR 整句转录（PCM 封装为 WAV）→ LLM 流式回复 → TTS 流式读取 PCM 分块、按 `tts.sample_rate` 增量重采样并编码 Opus 逐包下行播放。麦克风开启时，`chat.send` 文字补充复用同一 LLM + TTS 响应链路。麦克风关闭时，UI 发送 `text_only: true`，仅生成文字，不调用合成。

缺少 WebCodecs 的浏览器（如 Safari 14.1–18）自动切换到 48kHz PCM 回退通道（`/ws?audio=pcm`），无需 WASM/CGO；页面顶部显示当前编码。可用页面参数 `?audio=pcm` 或 `?audio=opus` 强制选择，便于测试。

断线恢复：UI 的 WebSocket 断开后自动重连（退避至 10s）；Core 在每个新连接 `hello` 后下发 `session.snapshot`（含 `control` 控制权标记），UI 据此恢复当前或最近会话的转录和状态，并按会话编号从 `/sessions/{id}` 读取已结束场次的评分。Core 重启后，进行中的会话按快照恢复控制权。已经进入收尾的会话会从恢复文件继续保存，未返回的识别标为缺失，不再开放发言。

### 评分

Core 保存收尾结果后通过 `session.idle` 确认结束。存在非空的练习者回答时才异步评分，结果写回 SQLite 并通过 WebSocket `score.result` 推送。缺失段不补零分。`GET /score` 返回最近写入的评分（无评分返回 404），异步完成顺序可能与会话结束顺序不同。UI 主评分面板只显示当前查看的会话，上一场迟到的评分会更新历史列表。`score.rerun` 重评最近结束的一场，使用当前连接对应的评分模型与评分维度，成功后替换该场旧分数。

历史会话：`GET /sessions` 返回已结束会话列表及最新评分摘要，`GET /sessions/{id}` 返回已保存的转录、收尾结果和评分。点击历史会话可查看详情。

### UI 进程

```bash
pnpm install
cd ui
pnpm dev
# 默认 http://localhost:5173；启动时自动探测并拉起 Core
```

`pnpm dev` 启动时会先探测 Core（默认 `http://127.0.0.1:8787/healthz`）：已运行则直接复用，未运行则自动以 `go run ./cmd/core` 拉起并等待健康检查通过；Vite 退出时会关闭由其拉起的 Core。可用 `CORE_TARGET` / `CORE_ADDR` 覆盖目标地址，`CORE_BIN` 指定预编译的 Core 可执行文件。

UI 通过 Vite 代理将 `/healthz`、`/config`、`/score`、`/sessions`、`/ws` 转发到 Core。
