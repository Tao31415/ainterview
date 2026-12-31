# ainterview 开发路线图

**2026-12-29，M1 切片 23–27 已合入 `main`，连练通过本地验收。** 首版 22 个切片的问题及复现步骤见[首版核对记录](roadmap-baseline.md)。切片 24 的[子票核对清单](https://github.com/Tao31415/ainterview/issues/26#issuecomment-8177719119)另行跟踪设备、模型和配置的异常场景。

| 切片与工单 | 合并记录 | 验收范围 |
| --- | --- | --- |
| [23 隔离两场练习](https://github.com/Tao31415/ainterview/issues/25) | [PR #49](https://github.com/Tao31415/ainterview/pull/49) | 连续发言顺序、迟到结果的归属 |
| [24 首次配置](https://github.com/Tao31415/ainterview/issues/26) 和 [25 单页控制](https://github.com/Tao31415/ainterview/issues/27) | [PR #50](https://github.com/Tao31415/ainterview/pull/50) | 空配置、逐项检查、只读页与中断恢复 |
| [26 收尾与末句](https://github.com/Tao31415/ainterview/issues/28) | [PR #56](https://github.com/Tao31415/ainterview/pull/56) | [等待上限、按序保存与失败重试](https://github.com/Tao31415/ainterview/issues/28#issuecomment-8177704997) |
| [27 按场评分与 M1 验收](https://github.com/Tao31415/ainterview/issues/29) | [PR #57](https://github.com/Tao31415/ainterview/pull/57) | [评分校验、按场重试与双通道连练](https://github.com/Tao31415/ainterview/issues/29#issuecomment-8177707313) |

## 产品目标

让个人面试练习者在本机完成一场可随时打断的语音练习，结束后能找回自己的回答，知道哪里可以改进，再针对薄弱点[重练](../GLOSSARY.md)。

沿用[面试约束模式](adr/0005-interview-constraint-prompt-plus-lightweight-structure.md)和[单活跃会话](adr/0012-single-session-first.md)。练习者可以选用本地或远端模型，会话数据仍由[本机 Core 进程](adr/0003-storage-embedded-in-core.md)保存。当前规划不涉及团队管理、多账号并发或跨设备同步。

## 开发顺序

下表的切片链接直达 [M1–M6 实现规格](roadmap-spec.md)中的交付行为和验收场景。规格按 48 条用户故事拆为 24 个建议切片，另列[各阶段必须保留的回归场景](roadmap-spec.md#testing-decisions)。六个阶段共用[总规格 Issue #24](https://github.com/Tao31415/ainterview/issues/24)，切片号与 Issue 编号独立。

| 阶段 | 建议切片 | 用户能完成的事 | 为什么在这里做 |
| --- | --- | --- | --- |
| M1 会话可靠性 | [23–27](roadmap-spec.md#m1-会话可靠性) | 首次配置并连续练两场，末句有去处，评分不串场 | 先保证后续回听和分析用的是本场材料 |
| M2 对话提速与练习配置 | [28–32](roadmap-spec.md#m2-对话提速与练习配置) | 选一套练习配置，面试官主动开场，随时可打断 | 在可靠的会话上缩短等待，保留当时的练习条件 |
| M3 回听与数据管理 | [33–36](roadmap-spec.md#m3-回听与数据管理) | 按实际问题听自己的回答，导出或删除练习数据 | 让每条反馈都可以定位到原题、原话和录音 |
| M4 评分报告 | [37–40](roadmap-spec.md#m4-评分报告) | 看懂分数依据，按场重跑，查阅各版报告 | 先明确哪些结果可以比较 |
| M5 同题重练 | [41–43](roadmap-spec.md#m5-同题重练) | 重新回答原题，对照同一维度的两次表现 | 用可核对的证据判断改进是否有效 |
| M6 macOS 交付 | [44–46](roadmap-spec.md#m6-macos-交付) | 无需安装开发工具即可启动，升级后能找回练习 | 用完整练习流程验收安装、启动和数据迁移 |

按验收结果推进，暂不承诺发布日期。M1 以连续自用为目标，M3 交付逐题回听，M5 验证同题重练效果，M6 覆盖没有开发环境的 macOS 用户。

## M1　会话可靠性

建议接续首版编号，按下表顺序实施。每个切片都从用户操作验证到 Core 处理和最终页面结果。编号用于本地规划。

| 建议切片 | 范围 | 通过条件 |
| --- | --- | --- |
| 23　隔离两场练习 | 将识别、生成、播报和持久化结果绑定到发起它们的会话。先把[延迟识别场景](roadmap-baseline.md)写成失败用例 | A 结束后才返回的内容不会在 B 中显示、播放、入库或参与评分。重连后查看历史仍归属正确 |
| 24　首次打开与配置检查 | 无配置时打开可编辑的配置面板，分别显示 Core、麦克风、播放和模型的可用情况。给出失败原因与重试入口 | 空目录启动不报错。拒绝麦克风权限仍可用文字。模型不可用时指明需要修复的配置，不把进程在线显示为模型可用 |
| 25　一个会话只由一个页面控制 | 重复开始复用原会话，第二页提示已有控制页。断线恢复原会话，空闲时禁止向练习发送音频或文字 | 双击开始、开两个标签页、刷新、重启 Core，仍只有一个会话和一个可发言页面。已保存的回答不丢失、不重复 |
| 26　可靠收尾 | 点击结束立即停麦、停播，停止新回复。处理已采集但尚未判停或仍在识别的末句，显示收尾进度和超时原因 | 末句正常返回时只保存一次。超时保留可用材料并标记缺失。重复结束不重复评分，收尾完成后才允许下一场开始 |
| 27　可信的评分状态 | 按会话展示评分中、完成、材料不完整、无需评分或失败。校验返回的维度与分数范围，失败可重试 | 无有效回答不调用评分。部分回答可用时只评已有内容，缺失不记零分。120 分等非法结果不覆盖有效分数。A 晚于 B 评分完成，页面仍显示所选场次 |

**切片 23 验证记录**　使用独立数据目录和本机模拟服务，分别启动首版与修改后的 Core。用同一条 WebSocket 连接发出 A 的语音，挂起识别，结束 A 后立即开始 B。B 不发言。等 A 评分完成再放行识别，结束 B，核对两场 `GET /sessions/{id}`、送评材料及重连快照。Opus 和 PCM 的结果一致。

| 观察项 | 首版 | 切片 23 |
| --- | --- | --- |
| A、B 历史消息数 | 0、2 | 0、0 |
| A、B 送评消息数 | 0、2 | 0、0 |
| 放行后触发的追问、语音合成次数 | 1、1 | 0、0 |
| 重连后 B 的消息数 | 2 | 0 |

同场两段识别逆序返回时，转录按开口顺序各保存一次，追问和评分都能看到两段回答。另用 Chromium 和合成音频验证两种通道。结束后旧音源队列已清空，上一场迟到的评分没有覆盖新场面板。尚未使用真实麦克风或外部模型测量性能。

上表中的 0 表示没有消息。切片 23 取消已结束场次的未完成任务，尚不等待末句，空场仍会发起评分。下方切片 26 用相同场景验证了末句保存、超时标记和无有效回答时跳过评分。切片 27 继续核对按场评分状态及结果校验。

可从仓库根目录运行以下 [WebSocket 回归用例](../core/internal/transport/server_test.go)，无需外部模型服务。

```sh
cd core
go test -race -count=1 ./internal/transport -run 'TestTransport(LateASR|SpeechDoesNot|KeepsSpeech|DelayedReplies|TextFollows|IdleInput|OverlappingScores|DisconnectedUtterance)'
```

**切片 24 验证记录**　使用隔离的 `CORE_CONFIG` 和 `CORE_DATA_DIR`，清除模型环境覆盖，启动真实 Core 与 Vite。首版问题在切片 23 合并后的 `d2ba3c8` 仍可复现，两个列表为 `null`，Chromium 打开时出现 `Cannot read properties of null (reading 'map')`。修复后查询与保存均返回数组，UI 也能编辑旧版返回的缺项和空值。

| 操作 | 实测结果 |
| --- | --- |
| 从空目录打开，添加评分维度和题目，保存并刷新 | Core 在线，另外五项为待检查。添加的内容仍在，未自动调用模型。缺少任一列表、显式空值与空数组均可编辑 |
| 仅配置本机对话模型，拒绝麦克风并阻止播放 | 检查后 `GET /sessions` 为空，`GET /score` 返回 404。仅对话生成通过即可开始。加入主动开场后，一场文字练习在检查之外会请求首题、追问和评分各一次 |
| 逐项注入认证失败、播放不可用、Core 离线，修复后重试 | 提示定位到相应项，错误未显示模拟凭据。挂起生成检查时识别仍可完成，约 10 秒后生成提示超时。刷新会取消挂起的检查，修复地址后重试成功 |
| 保存不支持的合成格式、非法服务地址或端口 65536 | 保存返回 400，配置查询仍返回原地址，原有配置仍能完成双工交互。更正后保存并刷新，查询能读到新值，凭据只返回是否已设置 |
| Deepgram 响应缺少候选列表或转录字段，合成服务声明返回 MP3 或 WAV | 识别和合成分别报告失败。恢复静音空转录和裸 PCM 后重试通过。浏览器覆盖缺少转录字段与 MP3，另两种响应由 WebSocket 用例覆盖 |
| 在 Chromium 分别指定 `?audio=opus`、`?audio=pcm`，恢复授权后检查并练习 | 检查用的音轨及时释放。以合成信号和静音驱动一轮语音，出现转录和追问，下行音频进入播放队列，结束后音轨已停止 |

**切片 24.5（[#55](https://github.com/Tao31415/ainterview/issues/55)）恢复授权后完成语音练习**　在 `1a531f3` 上，首题合成失败只更新开场状态，收尾时识别失败只记入缺失原因。两种情况都可能让对应模型仍显示「可用」。现在只有发起调用的连接收到对应的模型错误。只读页仍能看到开场或收尾结果。浏览器播放失败不会把合成服务标为未通过。

OpenAI 兼容接口与 ElevenLabs 的正式合成请求曾接受空响应和奇数字节的 PCM。现在两个适配器共用流式读取逻辑。跨 HTTP 分块的 16 位样本会拼齐后再交给重采样器，流结束仍缺一个字节或全程没有音频则提示检查 PCM 格式。

[浏览器专项](../scripts/verify-voice-practice.cjs)使用预置配置、隔离目录、真实 Core 和 Vite、静音 Chromium 与回环模拟服务。页面不带 `audio` 参数。保留 WebCodecs 时走 Opus，加载页面前移除四个音频接口时自动走 PCM。每条通道各连续练习两场。

- 第一场拒绝麦克风并阻止播放，只检查对话生成，完成文字回答和追问。恢复权限并逐项检查后，原会话编号不变，检查音轨已释放，没有音频帧或新增会话。手动开麦后，用合成信号和静音驱动判停，核对一条转录、一条追问、下行音频的回复编号与播放调度。点击结束时停止排队的音源并释放音轨。
- 第二场分别让首题合成、回答识别、追问合成和收尾识别失败。只有出错项转为「未通过」，修复后单独重试。首题重播不重复生成，追问合成失败仍保留文字，恢复后下一轮收到播放完成回执。两段识别缺失分别记在结束前和收尾阶段。
- 每场核对评分服务收到的原文。刷新后按会话编号比对历史详情、完整原文、录音归属和报告中的送评发言编号。每条回答和追问各保存一次，检查样本未进入练习或评分，第二场结束后第一场详情不变。

按[切片 27](#切片-27-和-m1-验收记录)准备浏览器依赖，在仓库根目录执行。脚本通过虚拟设备核对调度与停止，实际音量和外部模型识别质量仍待实测。

```sh
(cd core && go test -race -shuffle=on -count=1 ./internal/model ./internal/transport -run '^Test(TTS|ElevenLabs|Opening|TransportFinalization|TransportScoreRemembersMissingSpeechBeforeEnd)')
node scripts/verify-voice-practice.cjs
node scripts/verify-m1.cjs --opening
```

**切片 24.4（[#54](https://github.com/Tao31415/ainterview/issues/54)）语音识别与合成独立检查**　在 `e36eee7` 上，两项检查遇到 429 都会自动重试，第二次请求成功就掩盖了首次失败。兼容接口还会将数字型转录当成文字。现在三类模型检查均关闭 SDK 自动重试，正式练习和评分保留原策略。识别检查允许静音返回空字符串，拒绝缺失、空值或非字符串的转录字段。

[双工回归](../core/cmd/core/checks_test.go)覆盖 OpenAI 兼容接口、Deepgram 和 ElevenLabs。缺少声道、候选列表或候选转录字段均未通过。合成仅接受非空、按 16 位样本对齐的裸 PCM，拒绝空数据、奇数字节以及声明为 MP3、WAV、HTML 或 JSON 的响应。

[浏览器专项](../scripts/verify-speech-checks.cjs)在 Opus 和 PCM 下分别用真实 Core、Vite、静音 Chromium 和回环模拟服务验证以下行为。

- 检查前可见费用提示。保存后修改地址和模型但不再保存，仍只有主动点击的服务按原配置收到固定输入。识别收到 1 秒 16 kHz 单声道 16 位静音 WAV，合成收到「你好」。
- 分别返回 401、429、404，仅对应项提示修复。每次点击只有一次请求，单项重试成功。配置响应、页面和双工事件未回显模拟凭据或错误正文。
- 挂起任一项，直接在同一双工通道重复发送同类检查，服务仍只收到一次请求。另一项可完成。约 10 秒后请求取消，原项可重试。断线也会取消，重连后各项待检查，未自动重发。
- 三次会话快照相同，转录与历史为空，评分查询返回 404。没有双工音频帧或面试官播报。未使用实际设备或计费服务。

按[切片 27](#切片-27-和-m1-验收记录)准备浏览器依赖，在仓库根目录执行。

```sh
(cd core && go test -race -shuffle=on -count=1 ./cmd/core -run 'TestProviderCheck')
node scripts/verify-speech-checks.cjs
```

**切片 24.2（[#52](https://github.com/Tao31415/ainterview/issues/52)）纯文字练习**　以 `813ccfd` 为起点复测时发现，OpenAI 兼容服务返回 429 后一次检查会发出三次请求，首题生成失败时对话生成仍显示可用，空白追问也可能作为完整回复保存。现已关闭对话生成检查的 SDK 自动重试，正式练习和评分保留原策略。首题生成失败时，只有发起请求的控制页收到 `kind=llm` 错误。追问流结束仍无有效文字时保留回答，空白消息不进入历史或评分材料。

[浏览器专项](../scripts/verify-text-practice.cjs)用真实 Core、Vite、Chromium 和回环模拟服务，在 Opus 和 PCM 下分别核对以下行为。

- 停止 Core 后提示检查进程和端口。恢复后五项待检查。仅进程在线、双工通道重连中或对话生成尚未通过时均不能开新场。
- 检查前可见费用提示。认证失败、额度受限、地址错误、流式空白和超时均可单项重试，每次点击仅发送一份固定样本。超时请求取消，页面和双工事件不含模拟凭据或服务商错误正文。检查前后会话快照、历史和评分均未改变。
- 拒绝麦克风并阻止播放，语音识别和合成留空。暂缓投递开始确认时输入框和发送按钮均禁用。放行后核对文字确认和流式追问，结束刷新后历史恰有一场，详情和完整原文各有一条首题、回答和追问。全程无语音服务请求或音频帧。
- 另一场先通过语音识别与合成检查，麦克风和播放仍受阻。首题认证失败、追问地址错误或仅返回空白时，只有对话生成转为未通过。原场可重试开场。保存配置或断线重连均清除三项模型结果，未自动检查。

按[切片 27](#切片-27-和-m1-验收记录)准备浏览器依赖，在仓库根目录复测。

```sh
(cd core && go test -race -shuffle=on -count=1 ./cmd/core ./internal/transport -run 'TestProviderCheck|TestOpening|TestTextReplyRequiresVisibleContent')
node scripts/verify-text-practice.cjs
node scripts/verify-m1.cjs --opening
```

可在仓库根目录运行以下 [Core 回归用例](../core/cmd/core/checks_test.go)。浏览器复核按[首次打开与练习前检查](../README.md#首次打开与练习前检查)操作，分别切换网站麦克风权限，用本机模拟服务控制响应。设备测试使用 Chromium 虚拟麦克风和合成音频，未验证真实设备音量或外部模型质量。

```sh
cd core
go test -race -count=1 ./cmd/core -run 'TestFirstRun|TestProviderCheck|TestConfigUpdate|TestConfigSaveFailure'
```

**切片 24.3（[#53](https://github.com/Tao31415/ainterview/issues/53)）麦克风与播放独立检查**　在 `e36eee7` 上，检查中的按钮无法取消，初始化期间失去音轨仍会显示麦克风可用。现可单独取消设备检查，取消后该项回到待检查。采集启动后再次确认输入音轨仍有效。

[设备检查专项](../scripts/verify-device-checks.cjs)使用空配置、真实 Core、Vite 和静音 Chromium，在 Opus 和 PCM 下各通过以下 5 组。模拟浏览器权限和播放限制，用 Web Audio 生成音轨，实际听感仍需练习者确认。

- 首次打开没有申请权限或播放声音。拒绝授权与播放受阻分别显示修复方法。恢复授权并重试后音轨已停止，单独重试播放后短提示音收到结束事件，另一项结果不变。
- 等待授权时取消，在新检查已取得音轨后放行旧授权。旧音轨停止，新音轨仍活动。分别取消正在初始化的采集和播放，确认设备释放。
- 初始化期间终止音轨，页面提示找不到麦克风并允许重试。
- 分别挂起采集初始化、授权和播放，使用页面实际的 20 秒和 5 秒超时。超时后音轨停止、音频上下文关闭。重试成功后放行旧授权，旧音轨立即停止，结果保留。
- 全程无双工上行帧、HTTP 写请求或模型调用。刷新前后会话快照一致，转录与历史为空，评分查询返回 404。

按[切片 27](#切片-27-和-m1-验收记录)准备浏览器依赖，在仓库根目录执行。

```sh
node scripts/verify-device-checks.cjs
```

**切片 24.1（#51）首次配置与保存失败回退**　以 #50 及后续实现为起点补齐配置写入失败与新旧连接隔离。`core/cmd/core/config_recovery_test.go` 的 `TestConfigSaveFailureKeepsRuntimeAndConnections` 在隔离配置目录和数据目录下验证：端口 65536、含账号或查询参数的地址、不支持的判停采样率、合成格式及错填为服务商的凭据标记均返回 400 和修正提示；目录只读时保存返回 500 的权限提示，查询、文件和重启结果保持原值。失败后原连接与新连接均以原配置完成含文字回复、合成下行和评分的练习；更正后原连接继续使用旧模型，新连接使用新模型，重启后保持更正结果。

浏览器使用真实 Core、Vite、隔离配置与数据目录及本机模拟服务。`node scripts/verify-m1.cjs --config-save` 在 Opus 与 PCM 两种页面通道下验证 22 组场景：无配置文件、缺任一列表、显式空值、空数组、旧版缺字段配置及旧版响应均可编辑并留存已有内容，首次加载无模型请求；权重、标准与多行题目保存后刷新、查询和重启一致；已设置凭据留空保留，查询、保存响应、页面与认证失败提示均不回显模拟标记；非法参数与写入失败给出修正办法且不改变原配置；更正保存后各模型回到待检查，旧连接断开前仍用原配置，新连接使用新配置。

```sh
node scripts/verify-m1.cjs --config-save
```

**切片 25 验证记录**　Core 的 `session.snapshot` 与 `session.status` 增加 `control` 标记；`Conversation` 记录唯一存活的控制连接并随其断开释放，重复开始返回原会话编号，其他页面仅能查看状态与历史。空闲、非控制页及旧连接的语音、文字与结束均返回 `readonly` 拒绝，不解码、不落盘、不调用模型；控制页状态变化会广播给只读页。

| 操作 | 实测结果 |
| --- | --- |
| 两页同时开始，控制页重复开始并发言，另一页发语音、文字和结束 | 只创建一个会话；控制页得到原编号且转录不消失，只读页收到相同会话状态；拒绝帧不调用模型、不写音频或消息，随后正常提问的上下文不含被拒内容 |
| 空闲连接发语音与文字，再先开始会话 | 空闲输入返回 `readonly`，语音、文字和打断断言在开始后通过，模型上下文与持久化消息只有开始后的内容 |
| 关闭控制页，只读页点击开始恢复同场，旧页重连为只读后发迟到输入与结束 | 恢复同一编号和完整转录；迟到输入与结束被拒绝，原场继续由唯一控制页推进；结束一次再开始得到新编号 |
| 刷新、掉线及 Core 重启后核对快照与历史详情 | 进行中重启后首个连接恢复控制，第二个连接为只读，均看到同一会话与 2 条消息；结束后重启保持空闲，快照、评分与历史详情 4 条消息顺序一致且无重复，最多一个控制页 |

在 Chromium 用真实 Core、隔离数据目录和本机模拟服务完成双标签页验证；另在 `core/internal/transport/control_test.go` 用 Opus 与 PCM 两条真实双工连接覆盖拒绝、恢复与重启。使用本机模拟服务和浏览器默认文本输入，未测试真实麦克风或外部模型。

```sh
cd core
go test -race -shuffle=on -count=20 ./...
go test -race -count=1 ./internal/transport -run 'TestTransport(SingleController|ControlPage|RecoveryAnd|RestartKeeps|IdleInput)'
```

**切片 26 验证记录**　复用切片 23 的两条通道。在 `edeeb73` 发送 10 帧语音、不等静音就结束，Opus 和 PCM 均直接返回 `session.idle`，末句没有进入转录。现在有待处理输入时先返回 `session.status` 的 `finalizing`。以首次收到结束请求为起点，默认等待 5 秒，期间拒绝发言和新开场。无需等待识别时直接保存。

| 场景 | 核对结果 |
| --- | --- |
| A 未判停，结束后拦住识别，尝试开始 B，再放行 | B 未创建也未排队。A 只保存一条末句，无追问。评分仍在等待时可开始 B，B 的转录和评分输入均只含 B 的内容 |
| 两段语音夹一条文字，第二段先返回，重连后再放行第一段 | 快照仍是收尾中，待识别 1 段。评分材料依次为第一段、文字、第二段。带 A 编号的迟到结束不能结束 B |
| 第一段超时，第二段语音与文字已经返回 | 重连、重复结束和尝试开始都保持原截止时间。仅第一段标记超时，后两段按顺序送评。B 开始后放行的旧结果被丢弃 |
| 文字回复挂起或正在合成时结束 | 采集音轨终止，已调度的音源停止。迟到的生成内容和音频不再显示、保存或播放 |
| 刷新页面、收尾中重启 Core | 刷新仍展示收尾进度。重启保留已保存内容和排队文字，未恢复的识别标为缺失。同场不会重新开放输入 |
| 用另一连接持有 SQLite 写锁 | 页面保留「重试保存」，没有提前进入历史或评分。释放锁后重试只写入、评分各一次。首次写入受阻时重启也能找回结束请求 |
| 只有一段语音且识别失败或只返回空白 | 详情显示对应缺失原因，无有效回答，未请求评分 |

`session.status` 和 `session.snapshot` 在收尾中返回 `finalization`，包含截止时间（`deadline_at`，毫秒时间戳）、总段数、待识别数、缺失段和保存失败标记。重试保存时发送带原 `session_id` 的 `session.end`。最终的 `session.idle` 携带已保存的完整转录和是否发起评分。历史详情的 `finalization.missing` 用从 1 开始的位置标明收尾队列中的缺失范围。切片 27 增补了点击结束前已确认的缺失，带 `before_end: true`，从本场第一条练习者输入开始计数。旧场次无此字段。

浏览器验收使用真实 Core、Vite、Chromium、隔离数据目录和本机模拟服务。分别用 `?audio=opus` 和 `?audio=pcm` 覆盖未判停、超时刷新、写锁重试、重启、生成中结束、合成中结束、空白转录和识别失败。用 Web Audio 合成输入，核对音轨状态、音源停止、历史详情和实际送评材料。未使用真实麦克风、扬声器或外部模型。双工回归通过可控信号放行服务响应，超时用例缩短等待上限，浏览器使用默认 5 秒。

```sh
cd core
go test -race -count=1 ./internal/transport -run 'TestTransport(Finalization|LateASR|SpeechDoesNot|DelayedReplies|RecoveryAnd|OverlappingScores)'
go test -race -shuffle=on -count=20 ./...
```

### 切片 27 和 M1 验收记录

[切片 27](https://github.com/Tao31415/ainterview/issues/29) 覆盖用户故事 9–10。调整前，空对象、空值、120 分等 10 组非法响应会触发成功事件。识别在点击结束前失败时，历史详情还会漏掉缺失原因。现按 [ADR 0026](adr/0026-session-finalization-before-scoring.md) 将收尾、可用材料与初始评分状态一次提交。界面从选中会话的详情读取结果，材料完整性与评分状态分别展示。

| 验收场景 | 结果 |
| --- | --- |
| 空场、仅面试官发言、纯空白、全部缺失 | 评分服务零调用。摘要没有分数，详情显示无需评分 |
| 有效回答与缺失并存 | 识别在结束前失败和收尾超时都保留原因。模拟服务只收到已保存的有效内容，未插入缺失占位或零分 |
| 分数与维度 | 0 和 100 均可保存。缺字段、空值、数值溢出、越界、额外、重复或不匹配的维度均失败。无维度时只接受总分或空维度列表。非法重评保留旧总分、维度和时间 |
| B 比 A 先评分完成 | B 先得 100 分。A 随后得 0 分或返回非法的 120 分，B 始终保持选中。切回 A 后刷新，仍能看到对应分数或失败原因。重试 A 得 82 分，B 不变 |
| 修改模型和评分维度、重复重试 | 重试仍使用原模型、维度和回答。更换服务地址时拒绝向新服务送出原材料，恢复地址后可重试。同一尝试编号重复发送不多写 |
| SQLite 写锁、评分中重启 | 写锁期间显示保存失败，释放后可重试。重启时未完成的评分转为可重试的失败。下一场正在输入文字时重试原场，控制权、未发草稿和转录不变 |

**浏览器验收**　真实 Core、Vite、Chromium 160.0.8195.19，使用隔离目录、本机模拟服务和 Web Audio 合成信号。Opus 与 PCM 各从空配置启动，先拒绝麦克风并用文字练习，再恢复权限。每条通道各跑 3 对连续会话，分别在未判停、识别中、识别超时后放行末句。另各跑一对评分中重启与下一场重试，共 16 场。核对双页只允许一个控制页、重复开始、打断停播、结束停麦、断线恢复、375px 宽度、模型输入、历史和评分事件。无串场、静默丢段、重复写入、非法分数入库或页面异常。另复测切片 26 的 16 组浏览器场景，均通过。未验证物理麦克风、扬声器或外部模型质量。

**推送前复测**　分别在切片 26 的 `a46434e` 和切片 27 的 `c4d3310` 验证 Core 与 UI。两版均通过 9 个 Go 包的 20 轮随机顺序竞态测试、专项回归、静态检查和构建。在 `c4d3310` 上用 Chromium 161.0.8219.4 重跑下方脚本，Opus 和 PCM 各 8 场均通过。

**复测**　在仓库根目录运行以下命令。Core 以 WebSocket 驱动，使用 HTTP 历史和模拟服务收到的请求交叉核对。浏览器脚本会临时编译 Core，为两种通道分别启动本机服务并在结束后清理。需先安装项目依赖，使用带 `fetch` 的 Node.js 和可加载的 `playwright` 包。如已有独立 Playwright 环境，可将 `NODE_PATH` 指向对应的 `node_modules`，用 `CHROMIUM_BIN` 指定本机 Chromium 可执行文件。

```sh
(cd core && go test -race -shuffle=on -count=20 ./... && go vet ./... && go build ./...)
(cd core && go test -race -count=1 ./cmd/core ./internal/transport -run 'TestScore|TestTransport(Score|Scoring|OverlappingScores|Finalization|LateASR)')
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/verify-m1.cjs
node scripts/verify-m1.cjs
```

尚未安装 Playwright 时，可在临时目录准备浏览器依赖，不修改项目依赖清单。

```sh
pw_dir="$(mktemp -d)"
npm install --prefix "$pw_dir" --no-save playwright
"$pw_dir/node_modules/.bin/playwright" install chromium
NODE_PATH="$pw_dir/node_modules" node scripts/verify-m1.cjs
```

## M2　对话提速与练习配置

1. 保存并切换多套[练习配置](../GLOSSARY.md)，每套只包含面试官角色、评分维度和题库。把当前单套配置带入新版本。开始时记录选用的内容，之后编辑不改写已开始练习的依据。
2. 默认选择语音练习。用户主动开始前完成设备和模型检查，开始后由面试官问第一题。练习者可以打断、追问或补充文字。恢复同一会话时不重播开场。长对话需验证早先给出的关键信息能否用于后续追问。
3. 先测现有链路，随后按自然短句提前合成并顺序播报。打断时清空待播队列，迟到的旧音频不能再响。保留整段合成回退，记录每轮增加的合成请求数。

**阶段验收**　先切换两套题库和评分维度不同的配置，验证新场次按选中配置开场，新版本中已结束的场次仍能查到原配置。再固定设备、浏览器、模型与样本，对比整段和短句两种方案。样本覆盖短暂停顿、背景声、长回复和主动打断。以下为建议的比较标准，先记录基线再确定具体时延目标。

| 指标 | 测量方式 | 通过条件 |
| --- | --- | --- |
| 首次听到回复的等待 | 从用户说完到浏览器开始播放首段，记录中位数和 P95，另记判停耗时 | 长回复能在整条文字生成完成前开始播放，等待中位数下降，P95 不变差 |
| 打断与判停 | 从用户开口到旧音频停播，分别统计误打断、漏打断和话未说完被截断的次数 | 同批样本等待不变长，三类错误均不增加，旧音频恢复播放次数为零 |
| 兼容性与代价 | 分别用 Opus 和 PCM 记录成功轮次、合成请求数及回退结果 | 两条通道均能完成练习，回退不重复播报，能说明提速增加的调用量 |

若没有真实设备和服务商的对照数据，保留“待测”状态。模拟服务只验证顺序、取消和回退，不用于宣称真人体验已提速。

### 切片 28 本地验收记录

[多套练习配置与开场快照 #30](https://github.com/Tao31415/ainterview/issues/30) 的本地验收使用真实 Core、Vite 和 Chromium 161.0.8219.4，模型服务运行在本机，语音由 Web Audio 合成。开场快照与首版兼容规则见 [ADR 0030](adr/0030-practice-config-snapshots.md)。

| 场景 | 核对结果 |
| --- | --- |
| 首版数据库升级、重复启动 | 导入原角色、维度、题目库。缺少标准的首版维度可导入。重启不覆盖已编辑的配置，旧会话缺少依据时显示未知 |
| 编辑甲、选择乙、重启后继续甲 | 两个通道各练两场。甲场文字和语音追问使用相同的原始提示，自动评分沿用甲。乙场使用乙的提示和维度。切回甲后重评乙，仍使用乙场开场维度 |
| 保存失败与恢复 | 空名称、数据库写锁均保留旧配置。录音目录不可用时开场失败，重启后不会恢复出未开始的会话 |
| 历史与布局 | 核对每场的角色、题目、评分标准与会话编号，375px 下无横向溢出。另复跑 M1 双通道 16 场连练通过 |

**并发回归**　种子 `1798531294654728000` 下，原测试偶尔在第一页已经开场后才连接第二页。此时第二页收到进行中的只读快照符合协议。现在两页先完成握手，再并发开始，并同时核对只读页收到的广播和请求回执。另用发送文字后立即重复开始的时序，复现并修复回复读取面试约束和连接改写约束之间的数据竞争。以下三项在原种子下各通过 200 次，Core 全部 9 个包另通过 20 轮随机顺序竞态测试。

在仓库根目录按上文准备 Playwright，执行专项复测。第一条命令在 zsh 或 bash 下过滤正常连接日志并保留测试失败状态。随机种子固定用例顺序，无法固定协程调度。

```sh
(cd core && set -o pipefail && go test -race -shuffle=on -count=1 -v ./internal/transport 2>&1 | awk '!/transport: client (connected|disconnected)/ && !/^(=== RUN|[[:space:]]*--- PASS)/')
(cd core && go test -race -shuffle=1798531294654728000 -count=200 -run '^TestTransport(SingleControllerOnConcurrentStarts|RepeatStartDuringReply|UsesSessionPracticeSnapshotAfterEditAndSwitch)$' ./internal/transport)
(cd core && go test -race -count=1 -run 'TestPractice|TestLegacy' ./internal/storage ./cmd/core)
node scripts/verify-m1.cjs --practice
```

切片 28 验证了配置隔离，没有测量真实设备时延或外部模型效果。

### 切片 29 本地验收记录

[按所选配置主动开场 #31](https://github.com/Tao31415/ainterview/issues/31) 的状态与重试规则见 [ADR 0031](adr/0031-active-opening.md)。本地使用真实 Core、Vite 和 Chromium 161.0.8219.4，模型服务运行在回环地址，麦克风输入由 Web Audio 合成。三组脚本均使用独立临时数据目录。下表场数按每条音频通道分别计算。

| 回归 | 每条通道 | 核对内容 |
| --- | ---: | --- |
| 默认 M1 | 8 场 | 连续练习时逐条核对 A、B 各自的首题、回答、追问、历史和评分材料。B 开口时停止首题播报。另覆盖两页控制、末句收尾、迟到结果、重启和仅听首题 |
| `--practice` | 2 场 | 甲乙两套配置分别开场，核对首题提示词、后续上下文、编辑切换、重启、历史、评分与重评 |
| `--opening` | 5 场 | 空白首题原场重试、五项通过后仅文字开始、自动开麦被拒、TTS 和浏览器播放分别失败后重试、自然播完、播放中刷新、文字打断播报与生成。前三场没有回答，评分调用为零 |

Opus 与 PCM 共 30 场通过。Go 全部 9 包通过 20 轮随机顺序竞态测试，transport 种子为 `1798536061764327000`。另用写锁复现了首题提交失败，释放锁后同场重试，历史仅有一条成功提交的首题。旧客户端及旧会话不会自动开场。播放完成以浏览器解码和音频队列自然结束为准，物理设备、外部模型效果和实际提速仍待测。

在仓库根目录按 M1 的说明准备 Playwright，复测以下项目。

```sh
(cd core && go test -race -shuffle=on -count=20 ./... && go vet ./... && go build ./...)
(cd core && go test -race -shuffle=on -count=100 -run '^TestOpening' ./internal/storage ./internal/transport)
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/verify-m1.cjs
node scripts/verify-m1.cjs --opening
node scripts/verify-m1.cjs --practice
node scripts/verify-m1.cjs
```

### 切片 30 本地验收记录

[长会话保留关键条件与完整历史 #32](https://github.com/Tao31415/ainterview/issues/32) 的计量、摘录与恢复规则见 [ADR 0032](adr/0032-bounded-interview-context.md)。验收使用隔离的 SQLite 数据库和回环模拟服务。固定样本中的模拟面试官只在本次请求附有早期限制时，才针对该限制作出追问。

| 场景 | 本地观察 |
| --- | --- |
| 首轮限制离开近期窗口 | 首条回答先给出 1,800 个码点的背景，再明确要求使用离线节点甲七。继续交流 14 轮后，近期原文中已无首条回答，系统提示中的摘要保留一次限制。模拟面试官据此询问节点同步方案 |
| 两种对话模型协议 | 对 OpenAI 兼容和 Anthropic 两种实际适配器分别截取回环 HTTP 请求。开场和追问的文本峰值均为 8,190 rune，低于 8,192。固定样本的角色及 JSON 包装额外占用峰值分别为 723、722 个码点，单独检查 1,024 的测试余量 |
| 长中文和表情符号 | 修复前，超过 32 KiB 的文字在收到回执前触发 `StatusMessageTooBig`。修复后浏览器收到完整回执，超长单条发言的请求含省略号恰为 8,192 rune。后续语音补充仍能引用原回答末尾的条件 |
| 恢复、评分和隔离 | 断线重连、重新打开数据库、重启实际 Core 进程后仍可追问。逐条对照会话快照、历史详情和评分输入，完整顺序与原文一致。B 场提出同一个问题，只包含 B 的首题和发言 |
| 超限处理 | 首题重复引用题库第一题后超限时，文字和语音入口均未创建会话，也未调用模型。缩短配置后可以开始。旧场重试沿用快照。追问无法容纳最少输入时，回答仍入库并可评分，页面单独提示，不撤销模型就绪状态 |

Go 全部 9 个包通过 20 轮随机顺序竞态回归，transport 种子为 `1798544283757638000`。长会话专项在 session、transport 和 cmd/core 各通过 100 轮随机顺序竞态测试。另通过 45 秒上下文预算模糊测试。Chromium 161.0.8219.4 分别使用 Opus 和 PCM。每条通道完成长会话专项 2 场、开场专项 5 场、配置专项 2 场和 M1 回归 8 场，共 34 场。使用合成语音，未测试物理设备、外部服务商的真实 token 容量、模型追问质量或对话提速。

在仓库根目录按 M1 的说明准备 Playwright，复测以下项目。

```sh
(cd core && go test -race -shuffle=on -count=20 ./... && go vet ./... && go build ./...)
(cd core && go test -race -shuffle=on -count=100 -run '^Test(Context|SessionKeeps)' ./internal/session ./internal/transport ./cmd/core)
(cd core && go test -v -run '^TestContextProvider' ./cmd/core)
(cd core && go test ./internal/session -run '^$' -fuzz '^FuzzContextRuneBudget$' -fuzztime 45s -parallel 4)
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/verify-m1.cjs
node scripts/verify-m1.cjs --context
node scripts/verify-m1.cjs --opening
node scripts/verify-m1.cjs --practice
node scripts/verify-m1.cjs
```

### 切片 31 整段合成基线

[工单 #33](https://github.com/Tao31415/ainterview/issues/33) 的[测量规则](adr/0033-whole-utterance-baseline.md)和[逐轮原始记录](measurements/whole-utterance.json)与下表对应。2026-12-29 在 macOS arm64 上使用 Chromium 161.0.8219.4、48 kHz Web Audio 模拟双工设备和回环模型。对话、识别与合成模型均为模拟服务中的 `original`，音色 `local`，输出 24 kHz PCM。判停采用 16 kHz、RMS 阈值 500、静音 600 ms。

| 通道 | 成功 / 总轮数 | 预设合成失败 | 等待中位数 / P95 | 判停中位数 / P95 | 打断中位数 / P95 | 实际合成请求 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Opus | 12 / 15 | 3 | 754.354 / 1,005.021 | 618.001 / 624.984 | 13.979 / 24.646 | 15 次 |
| PCM | 12 / 15 | 3 | 737.313 / 992.646 | 608.803 / 616.989 | 19.313 / 19.313 | 15 次 |

时延单位为毫秒，每条通道的等待、判停各 12 个有效值，打断 3 个。每轮一次合成请求，包含主动取消与 HTTP 400。两条通道均未观察到误打断、漏打断、提前截断或旧音频复播。成功回复从首包到起声仍相隔约 116–127 ms。这个差值来自固定样本的前导静音及管线调度。另跑每通道 6 组共 60 轮，48 轮成功、12 轮预设失败，无额外异常。两批数据分开统计。

**本机复测**　在仓库根目录执行。第一、二行只需 Node.js。重新测量按[切片 27 的说明](#切片-27-和-m1-验收记录)准备 Playwright、项目依赖和 Go。指定的输出文件必须尚不存在。省略 `--out` 时在 `data/` 自动生成新文件。复测时延会随机器负载变化。

```sh
node scripts/measure-baseline.cjs --report docs/measurements/whole-utterance.json
node --test scripts/baseline/report.test.cjs
node scripts/measure-baseline.cjs --runs 3 --out data/baseline-local.json
node scripts/measure-baseline.cjs --report data/baseline-local.json
(cd core && go test -race -shuffle=on ./... && go test -race -shuffle=on -tags=baseline ./...)
ui/node_modules/.bin/biome check --config-path=ui scripts/
```

**真实设备、服务商及提速待测**　上表只验证模拟输入的测量顺序、取消和计数。实际对照单独记录，不与模拟样本合并。

1. 在专用测试目录准备无敏感内容的固定发言，分别包含句中短停、可重复背景声、请求长回复、播放中开口。另做合成失败对照。记录机器型号、操作系统、浏览器版本、输入输出设备与采样率、音量、网络、模型版本和音色、判停设置、提交与轮数。先固定整段方案，短句方案就绪后复用同批输入。
2. 经设备和服务使用者授权后，在独立目录启动带 `-tags=baseline` 的 Core，使用隔离配置并保留标准输出上的判停与全文结束时点。通过正常 UI 分别用 `?audio=opus`、`?audio=pcm` 开始，先完成检查再计数。用同一录音时钟的两条轨道分别采集发言与扬声器输出，用已知同步信号标定与主机时钟的偏移。通过仅记录时间、状态和次数的服务端计数核对每轮合成请求，排除预检与开场。不要记录凭据或提交真人音频。
3. 在双轨波形上人工复核说完、起播、打断起声和旧音消失的边界，逐轮记录有效值、失败原因、三类错误及复播次数，按 ADR 0033 的统计口径分通道比较。缺少可核对的边界或成对数据时保留待测。按[提速判定](roadmap-spec.md#m2-对话提速与练习配置)验收，不从模拟样本设定真人时延目标。

### 切片 32 短句合成与 M2 验收

[工单 #34](https://github.com/Tao31415/ainterview/issues/34) 的[短句合成与续播协议](adr/0034-sentence-playback.md)保留整段默认值。首题沿用原开场逻辑。普通回复可以按自然短句起播。只有全部已发段都确认播完、下一段尚未发送任何音频时，控制页才能选择从该段继续。

**2026-12-29 本机回环对照**　[成对原始记录](measurements/paired-playback.json)使用切片 31 的 macOS arm64、Chromium 161.0.8219.4、48 kHz 模拟双工设备、回环模型、音色、判停和五轮样本。两种模式均重新采集。每条通道、每种模式各 3 组，均为 12 轮成功、3 轮预设 HTTP 400。下表时延单位为毫秒，依次为中位数和 P95。

| 通道 | 模式 | 等待（12 轮） | 判停（12 轮） | 打断（3 轮） | 合成请求 |
| --- | --- | ---: | ---: | ---: | ---: |
| Opus | 整段 | 747.688 / 1,015.688 | 612.289 / 627.769 | 24.646 / 24.646 | 15 |
| Opus | 短句 | 741.688 / 750.354 | 614.186 / 626.803 | 24.646 / 24.646 | 105 |
| PCM | 整段 | 731.313 / 992.646 | 603.424 / 610.056 | 19.313 / 19.313 | 15 |
| PCM | 短句 | 731.313 / 748.646 | 606.293 / 618.479 | 13.979 / 19.313 | 105 |

- 6 次短句长回复中，首句均在全文生成完成前起播，提前约 120–133 ms。每轮依次收到 30 个段结束事件和 30 个播放确认。每次请求的固定模拟音频含 120 ms 前导静音和 320 ms 有效声音，因此不能从这些样本比较整轮播放时长或真人自然度。
- 每组按短停、背景声、长回复、主动打断、合成失败排列。整段各 1 次请求，短句分别为 1、1、30、1、2 次。长回复增加 29 次，失败轮增加 1 次整段回退。失败计入调用数。两种模式在两条通道下的误打断、漏打断、提前截断、旧音复播及缺失观测均为零。
- 首次复算把被 `llm.done` 隔开的同段音频包误计成多段。改为按回复编号、段号和结束事件核对，用同一批原始记录重算。真实乱序、段尾后又发包、提前回执、少段、回退次数和跨环境混比另有反例测试。
- **提速待测。** PCM 的模拟等待中位数持平，未满足两条通道均下降的目标。真实设备和服务商尚无成对数据。下一步按切片 31 的双轨复测步骤在相同条件下分别设置 `whole`、`sentence`，逐通道核对[提速门槛](roadmap-spec.md#m2-对话提速与练习配置)。继续保留整段默认值。

**2026-12-31 复测与实测准备**　基于 `5f76eef` 的 Core 和 UI，Chromium 161.0.8219.4 在两条通道各跑三组成对回环样本。60 轮中 48 轮成功、12 轮为预设合成失败，三类错误和旧音复播均为零。6 次短句长回复提前约 125–133 ms 起播。每条通道 15 轮的请求数仍由 15 增至 105。下表是独立批次，单位为毫秒，各列均为中位数和 P95。Opus 等待中位数和打断等待变长，继续保留整段默认值。**真实提速仍待测。**

| 通道 | 模式 | 等待 | 判停 | 打断 |
| --- | --- | ---: | ---: | ---: |
| Opus | 整段 | 747.021 / 999.688 | 617.103 / 627.734 | 13.979 / 19.313 |
| Opus | 短句 | 750.354 / 771.688 | 615.152 / 628.241 | 24.646 / 35.313 |
| PCM | 整段 | 737.313 / 992.646 | 606.747 / 617.701 | 19.313 / 24.646 |
| PCM | 短句 | 731.313 / 741.979 | 604.886 / 619.469 | 19.313 / 24.646 |

长会话回归在刷新与重启前逐次核对历史原文。延迟模型结束信号时，页面已显示的增量仍可被打断，不能据此认定回复已保存。另用一组独立回环对照核验 40 个 Core 计时点。双轨实测的隔离启动、记录模板、时点导入和逐通道复算见 [M2 实测清单](m2-acceptance.md)。

**回归与复测**　普通与 `baseline` 构建均执行 Go 竞态测试、静态检查和构建。浏览器在两条通道分别覆盖 M1 连练、两套配置交替开场、刷新与重启不重播、长会话恢复与原文、首段整段回退、失败段手动续播、播放边界不明、排队打断及迟到音频。手动续播无需开麦，不重复写入历史。合成中取消、忽略过期回执及对话模型中途失败另由双工通道测试覆盖。

在仓库根目录执行前两行可离线复算。其余命令使用[切片 27 的浏览器环境](#切片-27-和-m1-验收记录)。

```sh
node scripts/measure-baseline.cjs --report docs/measurements/paired-playback.json
node --test scripts/baseline/*.test.cjs
node scripts/measure-baseline.cjs --compare --runs 3
node scripts/verify-m1.cjs
node scripts/verify-m1.cjs --practice
node scripts/verify-m1.cjs --opening
node scripts/verify-m1.cjs --context
node scripts/verify-m1.cjs --sentences
```

## M3　回听与数据管理

- 按[实际提出的问题](adr/0028-practice-by-asked-question.md)组织回答，将连续多段转录和文字补充归入同一题，临场追问单列。归属不明时由练习者确认。面试官保留文字，练习者可逐段回听自己的原声。
- 新录音记录采样率和每段在音频中的起止位置。断线或重启后仍能定位。旧录音缺少可靠定位信息时明确提示，保留可读的文字和已有分数，禁止猜测时间位置。
- 默认本机保留。支持按场导出、只删录音或删整场。删除前列明范围，导出不含模型凭据。单删录音后文字和已有报告仍可读，不能再回听或基于该录音重新分析。

**阶段验收**　面试官问项目背景，练习者分两段说完并补一行文字，随后回答关于技术选型的追问。历史中应有两题，第一题能分别听到两段原声，文字补充没有虚构音频。重启后定位不变。验证导出可读、只删音频不丢文字、整场删除后历史和导出入口均无法再取回本场内容。

### 切片 33 逐题复盘

[工单 #35](https://github.com/Tao31415/ainterview/issues/35) 对应用户故事 21–22。题面范围、缺少标记时的处理、页面显示确认及并发保存见 [ADR 0035](adr/0035-question-review.md)。此项独立验证复盘，M2 真实设备和服务商提速仍待测。

| 验收场景 | 本机核对内容 |
| --- | --- |
| 主动开场、两段语音和一行补充、临场追问 | 甲场说完两段后刷新重连，再发文字补充。历史恰有两题。两句普通回应没有产生新题。前三段归首题，最后一段归追问。检查完整原文、合成输入、评分输入和重启后的来源 |
| 纯文字、多题及打断 | 乙场同一条回复里连问两题，重复文字按不同消息编号定位。已显示的中断片段进入待确认，确认后仍不补入评分。核对未回答题、人工选题、重启与甲场隔离 |
| 一段追问内有两问 | 丙场重连后作答。题面和回答均待确认，逐题评分索引只含首题。从带表情和 CRLF 换行的原文先选第二问、再选第一问。空白选区无法提交，恢复重叠题面返回 400。指定回答后重启，第二问独有该段回答，第一问留空，原文和原报告不变 |
| 展示回执 | 双工通道连续中断三次生成，仅保留第二次确认展示的前缀。跨场、越界、倒退、过期和缺少回执均不补题。通过历史详情和模拟服务收到的请求检查原文、后续上下文及评分 |
| 两页编辑、取消与恢复 | 保留冲突选择，取消首题后仅原有三段回到待确认。恢复后逐段重新指定，已有总分和原文不变。桌面和 375px 宽度均能使用。待确认题面和中断片段均可从原文选题 |
| 快照送达时保存 | 让连接在客户端收到快照后暂缓完成写入，触发复盘变更。客户端先收到快照，再收到本场的 `review.changed`，不会漏掉通知 |
| 旧历史与非法写入 | 旧发言来源未知，按码点拆分含表情符号的题面。拒绝跨场、越界、重叠、引用练习者原文和未结束会话。相同版本并发保存只有一个成功，重启后版本和归属一致 |

**2026-12-31 本机复测**　Chromium 161.0.8219.4 在 Opus 和 PCM 各通过上述 3 场。使用回环模型、临时 SQLite 数据库和合成输入。[#34 第 5 项](https://github.com/Tao31415/ainterview/issues/34)仍缺真实成对数据，#35 保留依赖。按切片 27 的说明准备 Playwright，原有五组浏览器回归仍按切片 32 运行。

```sh
(cd core && go test -race -shuffle=on -count=5 ./... && go test -race -tags=baseline ./...)
(cd core && go test -race -shuffle=on -count=20 -run '^Test(ReplyQuestion|QuestionMarkers|ContextMarkers|Review)' ./cmd/core ./internal/interview ./internal/transport)
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/
node scripts/verify-m1.cjs --review
```

### 切片 34 逐段回听

[工单 #36](https://github.com/Tao31415/ainterview/issues/36) 对应用户故事 23–24。定位、段内停顿、收尾和读取规则见 [ADR 0036](adr/0036-answer-audio.md)。本次验收覆盖复盘回听。导出、删除和 M2 真实提速仍待后续验证。

**2026-12-30 本机验收**　真实 Core、Vite 和 Chromium 161.0.8219.4，使用隔离目录、回环模型和合成信号。每条通道各重复 3 场。两段都转录成同一句，录音各含两次 400 毫秒的声音和中间 200 毫秒的停顿。第一段识别挂起时刷新控制页并切换采样率，第二段先返回。另补一条文字。改用 8 kHz 配置重启 Core，再从历史逐段回听。

| 通道 | 第一段，16 kHz | 第二段，24 kHz | 两段实测停顿 |
| --- | --- | --- | --- |
| Opus | 440 Hz，1,010 ms | 880 Hz，1,000–1,010 ms | 200 ms |
| PCM 回退 | 440 Hz，1,000–1,010 ms | 880 Hz，1,000–1,010 ms | 190–200 ms |

AudioWorklet 在浏览器输出路径按 10 毫秒窗口分别检测两种频率。表中时长从首个检出窗口到末个检出窗口，包含中间停顿。各次播放均未检出另一段标记。初版逐个 128 采样点音频块检测时，单一纯音在起声边缘也可能被误认成另一种频率。调整后另在 44.1 kHz 和 48 kHz 下验证 44,208 组纯音边缘样本及两种标记混合的反例。浏览器静音运行，没有使用物理麦克风、扬声器、真人录音或付费服务。

| 场景 | 本机核对内容 |
| --- | --- |
| 识别逆序与末句 | 双工通道输入已知 PCM，在判停前结束，按采样点比对返回的 WAV。内部停顿完整，尾静音被排除。收尾时重启，已返回的第二段仍能回听，迟到的第一段没有补写 |
| 切换与恢复 | 播放中或请求挂起时选择另一段，旧段不再播放。手动停止、关闭详情、切换视图、播放失败后重试、改归待确认、375px 宽度均通过 |
| 旧记录和文件变化 | 旧场保留文字和总分。文件截短只禁用越界片段，缺失时不能回听。等长范围被替换时读取失败。面试官和文字补充没有播放按钮 |
| 会话隔离 | 未结束、跨场和非语音读取均被拒绝。改变回答归属、重启和另开一场后，原片段的 WAV 内容不变 |

按[切片 27 的说明](#切片-27-和-m1-验收记录)准备 Playwright，在仓库根目录执行以下命令。原有五组浏览器回归见[切片 32](#切片-32-短句合成与-m2-验收)。

```sh
(cd core && go test -race -shuffle=on -count=5 ./... && go test -race -tags=baseline -shuffle=on -count=1 ./...)
(cd core && go test -race -shuffle=on -count=20 -run '^Test(AnswerAudio|Segmenter|ReviewLegacy|TransportFinalization)' ./cmd/core ./internal/audio ./internal/transport)
(cd core && go vet ./... && go vet -tags=baseline ./... && go build ./... && go build -tags=baseline ./...)
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/
node scripts/verify-m1.cjs --review
node scripts/verify-m1.cjs --answer-audio
```

### 切片 35 按场导出

[工单 #37](https://github.com/Tao31415/ainterview/issues/37) 对应用户故事 25–26。[ADR 0037](adr/0037-session-export.md) 说明清单、确认和离线格式。选定已结束会话后，在「会话复盘」点「导出本场」。按题核对文字、原声范围和分数，再确认下载。完整解压后打开 `index.html`，无需启动 Core。

**2026-12-30 本机验收**　使用隔离的 Core 数据目录、Vite、Chromium 161.0.8219.4、回环服务和合成输入。Opus 和 PCM 回退通道分别完成下列核对。

| 场景 | 核对结果 |
| --- | --- |
| 选择 A，最新场次是 B | A 的项目背景题下有两段语音和一行文字补充，技术选型追问下有一段文字。手动调整归属、重启并完成 B 后再选 A。清单和离线页均为 2 题、4 段发言、2 段原声，A 总分 81 和维度分未被 B 的 93 分替换 |
| 离线核对 | 在 375 像素视口核对预览，实际下载并解压。两个 WAV 均与按消息读取的原声逐字节相同。全新断网浏览器上下文用文件地址打开页面，核对回答顺序，两段音频均播放至结束，未发出网络请求 |
| 资料范围 | B 仅有文字且尚无评分时可导出，包中只有离线页和清单。模拟 A 的录音文件丢失后，四段文字和原评分保留，包内没有音频。逐项检查无另一场原文、题库、角色、评分标准、模型凭据或服务地址 |
| 确认前变化 | 预览后评分返回或录音消失，旧清单无法下载，重新核对后可继续。按 Esc 取消预览、在响应挂起时取消下载均未产生多余文件 |

HTTP 回归还覆盖了旧场没有位置、未知来源、缺失发言、零分、同文不同录音、非回答排除、复盘修改、未结束会话、跨场确认、文件截短和等长替换。测试不使用真人录音、付费服务或物理设备。文件丢失由测试目录内移除合成录音模拟。删除操作和 M3 整体验收由切片 36 接续。多版报告由 M4 接续。

按[切片 27](#切片-27-和-m1-验收记录)准备 Playwright，另需系统命令 `unzip`。在仓库根目录执行以下命令。其余五组浏览器回归见[切片 32](#切片-32-短句合成与-m2-验收)。

```sh
(cd core && go test -race -shuffle=on -count=5 ./... && go test -race -shuffle=on -count=1 -tags=baseline ./...)
(cd core && go test -race -shuffle=on -count=20 -run '^Test(SessionExport|AnswerAudio|Segmenter|ReviewLegacy|TransportFinalization)' ./cmd/core ./internal/audio ./internal/transport)
(cd core && go vet ./... && go vet -tags=baseline ./... && go build ./... && go build -tags=baseline ./...)
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/
node scripts/verify-m1.cjs --review
node scripts/verify-m1.cjs --answer-audio
node scripts/verify-m1.cjs --export
```

### 切片 36 删除本机资料与 M3 验收

[工单 #38](https://github.com/Tao31415/ainterview/issues/38) 对应用户故事 27–28，接续[按场导出 #64](https://github.com/Tao31415/ainterview/pull/64) 合入 `main` 的 `9982bf1`。[ADR 0038](adr/0038-session-deletion.md) 记录确认、清理中断、重试与评分的边界。

**2026-12-30 本机验收**　启动真实 Core、Vite 和 Chromium 161.0.8219.4。Opus 和 PCM 回退通道分别使用独立临时目录、回环模型与合成音频。每条通道从同一组 M3 场景开始，依次核对复盘、重启回听、导出和删除。

| 场景 | 核对结果 |
| --- | --- |
| 甲场两题 | 项目背景下有两段语音与一行文字补充，技术选型追问下有一段文字。取消题目、恢复并逐段确认归属，重启后原文、归属和 81 分不变。完成乙场后从历史再选甲场，乙场 93 分不串场 |
| 回听与离线副本 | 两段分别只检出 440 Hz 与 880 Hz。一次完整双通道复测中，四次回听各约 1,000 ms，段内停顿各约 200 ms。375px 下预览并下载 ZIP，两份 WAV 与回听接口逐字节相同。断网解压打开离线页，按题阅读并播完两段，未请求外部资源 |
| 取消与只删录音 | 按钮和 Esc 取消都未发删除请求，原文件字节及详情不变。确认只删录音后两页同时停播，第三页原预览关闭，旧确认返回 412。重启后旧回听地址仍为 404。新 ZIP 仅含离线页和清单，四段发言、成绩和归属保留 |
| 删除整场与重试 | 在临时录音路径放置含标记文件的目录，模拟无法清理。确认后甲场在两页消失，列表、详情、原声、评分和导出均取不到甲场资料。重启后仍可重试，重试失败未递归删除标记。恢复路径后重试成功。乙场资料和手中另存的甲场 WAV 不变 |
| 迟到的评分 | 另建丙场，挂起评分后删除整场，再放行响应。页面转录、事件流、历史与重启后的快照均无丙场资料，最近成绩仍为乙场 93 分 |

HTTP 和双工通道用例另验旧资料无可靠定位、零分、错误确认、进行中拒绝、数据库提交失败回滚、恢复旧文件无法恢复回听、两种范围中断后重试、删除旧场不影响活跃场、已开始传输的 WAV 和 ZIP 中止。只删录音时正在进行的文字评分仍可保存。删除整场后评分请求被取消，复盘、评分任务、维度分和消息关联数据均已清理。

按[切片 27](#切片-27-和-m1-验收记录)准备 Playwright，另需系统 `unzip`。在仓库根目录运行下列命令。切片 32 另列五组原有浏览器回归。

```sh
(cd core && go test -race -shuffle=on -count=5 ./... && go test -race -shuffle=on -count=1 -tags=baseline ./...)
(cd core && go test -race -shuffle=on -count=20 -run '^Test(SessionExport|AnswerAudio|Segmenter|ReviewLegacy|TransportFinalization|SessionDeletion)' ./cmd/core ./internal/audio ./internal/transport)
(cd core && go vet ./... && go vet -tags=baseline ./... && go build ./... && go build -tags=baseline ./...)
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/
node scripts/verify-m1.cjs --review
node scripts/verify-m1.cjs --answer-audio
node scripts/verify-m1.cjs --export
node scripts/verify-m1.cjs --deletion
```

本次验证覆盖 M3 的本机资料管理流程。没有使用真人录音、物理设备或付费模型，无法据此确认真实听感或 [#34](https://github.com/Tao31415/ainterview/issues/34) 的真实提速。多版报告和重练关联需在 M4、M5 接入后继续验证删除边界。

## M4　评分报告

- 整场保留总分和维度分。每题按适用维度给分，引用真实回答原句，解释原因并给出下一次能尝试的改进建议。点击依据可定位到 M3 的回答，录音可用时可回听。
- [表达分析](adr/0027-content-score-and-delivery-analysis.md)单列语速、停顿等可测信息。纯文字、已删录音或无法可靠定位时说明原因，不编造测量值，不影响内容分数。
- 允许选择任意包含有效回答的已结束会话[重跑评分](adr/0029-versioned-scoring-reports.md)。每次成功都新增报告，能查到当时使用的维度、权重、标准与评分模型。失败保留此前的报告。旧数据缺少依据时明确标为未知。

**阶段验收**　在 A、B 两场结束后修改评分标准，对 A 重跑。A 的新旧报告都可读，B 不变。逐项核对引用确实出自该场该题的回答。无依据、越界分数或虚构引文不能作为有效结论，缺失材料必须可辨认。

### 切片 37 评分报告版本与旧成绩

[工单 #39](https://github.com/Tao31415/ainterview/issues/39) 对应用户故事 29–30，接续 [M3 删除与整体验收 #65](https://github.com/Tao31415/ainterview/pull/65) 合入 `main` 的 `3d31d48`。[ADR 0039](adr/0039-score-report-history.md) 说明旧库升级、场内编号、送评发言和导出范围。

**2026-12-30 本机验收**　使用临时 SQLite 数据库、真实 Core、Vite、Chromium 161.0.8219.4 和回环模型。Opus 与 PCM 回退通道分别从含首版成绩的数据库启动。报告专项使用文字作答，原有 M3 场景继续使用合成音频。

| 核对项 | 观察结果 |
| --- | --- |
| 旧成绩与缺项 | 旧场总分 0、维度分 36 可查。权重、标准、模型、送评发言和引用原句未知。没有套用新配置。切换场次、重启、删除另一场后旧场仍只有一版 |
| 自动评分与重新评分 | 两段回答得到第 1 版，总分 81、维度分 74。编辑练习配置并更换模型后从最近一场重新评分，第 2 版总分 92、维度分 98。两次收到的送评材料相同，均保留开场标准和权重 0，模型名称分别为 `original` 和 `revised` |
| 失败与选择 | 查看第 1 版时再次提交，模拟返回 120 分。列表提示失败并保留 92 分，选中版本不变。重启后两版和送评发言仍可查。375 像素宽度下版本选择、预览和离线页无横向溢出 |
| 导出与删除 | 选中第 1 版时导出仍包含两版，断网页面可按发言编号核对原文。只删录音后再次下载，两版不变。删除整场后重启，历史只剩原来的旧场 |

**首版真实升级**　另在临时目录用首版 `3ee3a9e` 的 `Store` 写入同场 61、72 分。升级前 SQLite 仅剩 72 分，维度 `legacy` 为 73 分。用新版 Core 打开，旧成绩为第 1 版，模型和标准未知。从双工通道请求对最近一场重新评分，重启后 HTTP 详情与 ZIP 均有两版。第 2 版总分 95，维度 `new` 为 87 分。没有补造首版已覆盖的 61 分。SQLite 完整性检查返回 `ok`，外键检查无异常。

Core 另用不同维度和权重核对模型返回的逆序维度、跨重启重试、重复请求、相同分数独立成版、缺项与零值、迁移和维度分写入失败回滚。复盘改为非回答不改写原报告，导出包不含该段原文和编号链接。新增版本后原导出确认失效。整场删除后核对数据库无残留版本或维度分。

按[切片 27](#切片-27-和-m1-验收记录)准备 Playwright，报告专项另需系统命令 `sqlite3` 和 `unzip`。在仓库根目录执行以下命令。原有九组双通道浏览器回归见[切片 36](#切片-36-删除本机资料与-m3-验收)和[切片 32](#切片-32-短句合成与-m2-验收)。

```sh
(cd core && go test -race -shuffle=on -count=5 ./... && go test -race -shuffle=on -count=1 -tags=baseline ./...)
(cd core && go test -race -shuffle=on -count=20 -run '^Test(Score|StoreScore|ScoringRoute|TransportScore|TransportScoring|TransportOverlappingScores|SessionExport|SessionDeletion|AnswerAudio|Segmenter|ReviewLegacy|TransportFinalization)' ./cmd/core ./internal/audio ./internal/model ./internal/storage ./internal/transport)
(cd core && go vet ./... && go vet -tags=baseline ./... && go build ./... && go build -tags=baseline ./...)
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/
node scripts/verify-m1.cjs --reports
```

当前仅接入评分版本和既有的最近一场重评入口。逐题引文、表达分析、指定历史会话按新标准重跑和 M4 整体验收分别由切片 38–40 接续。未使用真人录音、物理设备或付费服务。[#34](https://github.com/Tao31415/ainterview/issues/34) 的真实提速仍待测。

### 切片 38 逐题评价与原句依据

[工单 #40](https://github.com/Tao31415/ainterview/issues/40) 对应用户故事 31–32。在[切片 37 的 PR #66](https://github.com/Tao31415/ainterview/pull/66) 合入 `main` 的 `c895fc6` 上，按[逐题评价与原句核对](adr/0040-question-evidence.md)扩展报告。保留原整场分数和既有的重评入口。

**2026-12-30 本机验收**　临时 SQLite、真实 Core 和 Vite、回环模型、Chromium 161.0.8219.4。Opus 与 PCM 回退通道分别执行以下步骤。

| 操作 | 核对结果 |
| --- | --- |
| 第一场先说再打字，两道题均回答「断网也能用。」 | 索引中的第 2、4 条消息分别是本题的语音和文字。点击依据后只高亮目标段，焦点落在原句上。第一段回听测得 440 Hz 标记和约 200 毫秒停顿，第二段无音频控件 |
| 连问两道题后补充一句，再留下最后一题未答 | 补充仍进入整场材料，两题都注明归属待确认。最后一题显示未回答。第 1 版整场 81 分，前两题的维度分 0、74 各有原句、理由和建议 |
| 确认补充归属再重新评分 | 模型收到相同对话，索引增加已确认回答。第 2 版整场 92 分，分别显示证据不足、87 分和不适用。没有为缺项补零。第 1 版保持不变 |
| 选回旧版，再返回带虚构引文的 99 分 | 评分失败，摘要仍为 92 分，选中版本仍为第 1 版。改归属后，原句定位到完整原文并提示变化 |
| 重启、只删录音、导出、断网核对 | 两版均可读，原声标为已删除。ZIP 的两条同文链接分别定位到原发言。375 像素宽度下应用和离线页无横向溢出 |
| 另一场以纯文字回答相同题面 | 没有新麦克风轨道，原句仅指向新场文字。切回第一场后高亮已清除，旧报告和回答仍可定位 |

Core 专项另用两维度乱序结果和相同原句验证错场、错题、引用面试官、缺失原句或建议、未知维度、重复字段、标点引文、越界分数与不完整响应。非法结果一律保留原报告。独立测试部分归属未定、全部非回答、排除后导出、评分中修改归属、失败后跨重启重试，以及旧报告和无归属快照的旧任务升级。

按[切片 27](#切片-27-和-m1-验收记录)准备 Playwright，确保系统可用 `sqlite3`、`unzip`。在仓库根目录执行以下命令进行完整回归。也可单独执行 `node scripts/verify-m1.cjs --evidence` 核对新增场景。

```sh
(cd core && go test -race -shuffle=on -count=5 ./...)
(cd core && go test -race -shuffle=on -count=1 -tags=baseline ./...)
(cd core && go test -race -shuffle=on -count=20 -run '^Test(Score|StoreScore|ScoringRoute|TransportScore|TransportScoring|TransportOverlappingScores|SessionExport|SessionDeletion|AnswerAudio|Segmenter|ReviewLegacy|TransportFinalization|Evidence|Question)' ./cmd/core ./internal/analysis ./internal/audio ./internal/model ./internal/storage ./internal/transport)
(cd core && go vet ./... && go vet -tags=baseline ./... && go build ./... && go build -tags=baseline ./...)
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/
node --test --test-reporter=dot scripts/baseline/report.test.cjs
node scripts/measure-baseline.cjs --report docs/measurements/paired-playback.json
node scripts/verify-m1.cjs
for flag in --practice --opening --context --sentences --review --answer-audio --export --deletion --reports --evidence
do
  node scripts/verify-m1.cjs "$flag" || exit 1
done
```

浏览器音频来自合成信号。未使用真实麦克风、扬声器、真人录音或付费模型，未判断真实服务的建议质量。[#34](https://github.com/Tao31415/ainterview/issues/34) 第 5 项真实提速仍待测。表达分析、指定会话重跑与 M4 整体验收由切片 39–40 接续。

### 切片 39 表达分析

[工单 #41](https://github.com/Tao31415/ainterview/issues/41) 对应用户故事 33–34。基于[切片 38 的 PR #67](https://github.com/Tao31415/ainterview/pull/67) 合入 `main` 的 `2c5c43b`。在已结束的会话里展开「表达分析」，查看每段转录的语速、停顿和未计入原因。[计算口径与不可测场景](adr/0041-delivery-analysis.md)独立于评分报告版本。

**2026-12-30 本机验收**　临时 SQLite、真实 Core 和 Vite、回环模型、Chromium 161.0.8219.4。浏览器每条通道各练三场。A、B 各有两段语音和一段文字。语音分别含 440 Hz 和 880 Hz 信号，各有两段 400 毫秒的声音。A 的段内停顿各 200 毫秒，B 仅将第一段停顿改为 400 毫秒。两段转录逆序返回。C 仅输入文字。

| 通道与场次 | 计入转录 | 录音总时长 | 段内停顿 | 字/分钟 | 内容分 |
| --- | --- | --- | --- | --- | --- |
| Opus A | 2 段共 9 字 | 2.04 秒 | 2 次共 380 毫秒 | 264.7 | 86 |
| Opus B | 2 段共 9 字 | 2.24 秒 | 2 次共 580 毫秒 | 241.1 | 86 |
| PCM A | 2 段共 9 字 | 2.04 秒 | 2 次共 380 毫秒 | 264.7 | 86 |
| PCM B | 2 段共 9 字 | 2.24 秒 | 2 次共 580 毫秒 | 241.1 | 86 |
| 两通道 C | 只有文字 | 不可测 | 不可测 | 不可测 | 79 |

- 录音位置取自输入帧，浏览器的每段时长和停顿与合成样本允许相差 50 毫秒。上表为一次实测。A、B 在同一轮提出两题，回答归属都待确认，评分请求没有场次专属的逐题索引。逐字段比较完整请求体，两场一致，整场得分和历史摘要一致。另用切片 38 专项回归有逐题索引的情况。
- 375 像素下展开计算口径和每段结果，无横向溢出。重启后重新读取 A，改动录音第二段的一个字节，仅第一段计入。恢复后两段可测。只删录音后，即使此前的分析响应迟到，页面也不再展示旧数值。两场原报告均保留。
- B 的第一段改为非回答，保存后只统计第二段。模拟读取失败后重试，内容分仍为 86，未新增评分请求。切换到纯文字场次再返回 A，只显示录音已删除和原报告。
- Core 专项以 16 和 24 kHz 两段录音核对 13 字、3 秒、260 字/分钟和 2 次共 500 毫秒停顿。另测 150 毫秒边界、真实零次、仅标点、全静音、来源未知、旧位置缺失、文件替换和截短、只删录音后放回文件再重启、删除整场以及未结束会话。

按[切片 27](#切片-27-和-m1-验收记录)准备 Playwright，系统需有 `sqlite3` 与 `unzip`。在仓库根目录执行下列完整回归。单独复测新场景用 `node scripts/verify-m1.cjs --delivery`。

```sh
(cd core && go test -race -shuffle=on -count=5 ./...)
(cd core && go test -race -shuffle=on -count=1 -tags=baseline ./...)
(cd core && go test -race -shuffle=on -count=20 -run '^Test(Score|StoreScore|ScoringRoute|TransportScore|TransportScoring|TransportOverlappingScores|SessionExport|SessionDeletion|AnswerAudio|Segmenter|ReviewLegacy|TransportFinalization|Evidence|Question|Delivery|SessionDelivery)' ./cmd/core ./internal/analysis ./internal/audio ./internal/model ./internal/storage ./internal/transport)
(cd core && go vet ./... && go vet -tags=baseline ./... && go build ./... && go build -tags=baseline ./...)
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/
node --test --test-reporter=dot scripts/baseline/report.test.cjs
node scripts/measure-baseline.cjs --report docs/measurements/paired-playback.json
node scripts/verify-m1.cjs
for flag in --practice --opening --context --sentences --review --answer-audio --export --deletion --reports --evidence --delivery
do
  node scripts/verify-m1.cjs "$flag" || exit 1
done
```

本机验证只使用合成信号和模拟服务。未验证真人语速、设备噪声或真实模型质量。[#34](https://github.com/Tao31415/ainterview/issues/34) 第 5 项真实提速仍待测。指定历史会话重跑评分及 M4 整体验收留到切片 40。

### 切片 40 指定会话重跑评分与 M4 验收

[工单 #42](https://github.com/Tao31415/ainterview/issues/42) 对应用户故事 35–36。基于[切片 39 的 PR #68](https://github.com/Tao31415/ainterview/pull/68) 合入 `main` 的 `1a20c75`。在「历史会话」中选定一场，保存复盘后点「重跑评分」，核对送评发言、模型、维度、权重和标准。详见[操作步骤](../README.md#对历史会话重跑评分)与[重跑、重试和兼容规则](adr/0042-session-rescore.md)。

**2026-12-30 本机验收**　使用临时 SQLite、真实 Core 和 Vite、Chromium 161.0.8219.4 及回环模拟服务。Opus 与 PCM 各执行同一组操作。A 的面试官同时提出两个问题，练习者只留下一段语音转录「断网也能查询本机题库。」。B 随后用文字作答，自动评分 83。修改练习配置后再选 A，保存回答归属，按新标准重跑。表中分数均由模拟服务指定，用来核对请求、版本和摘要。

| A 的操作 | 历史摘要 | 报告与依据 |
| --- | --- | --- |
| 自动评分 | 78 | 第 1 版使用开场维度，权重为 0，回答归属待确认 |
| 取消确认，另一次核对时从其他页面改标准 | 78 | 两次都没有调用评分模型。过期确认提示重新核对 |
| 将转录归入第一题，用权重 0.75 和标准「说明离线目标和取舍」重跑。等待期间切到 B 并刷新 | 92 | 第 2 版按新条件评价。原句「查询本机题库」可跳到对应发言并回听。第 1 版仍待确认 |
| 分三次返回错题、101 分、虚构引文 | 失败，保留 92 | 每次均显示失败原因。仍只有第 1、2 版，两版内容均未改变 |
| 再改标准并重启 Core，点「重试评分」 | 93 | 第 3 版。完整模型请求与失败时一致，采用第 2 版的标准 |
| 只删录音，再按第三套标准重跑 | 96 | 第 4 版。仍可定位文字，回听与表达分析明确不可用。ZIP 清单的四份报告与详情逐项一致，包内没有 WAV |

- 两条通道各发起 8 次评分，包括 A、B 自动评分各一次。B 的整份详情和 A 的开场配置始终不变。375 像素下核对窗口和页面均无横向溢出。
- Core 专项覆盖改模型后旧连接提交、核对后修改归属、重复提交、断线重连、跨重启重试、首次给无评分任务的旧会话评分、有效零分、未知或已删目标、进行中、收尾中、空白及全部标为非回答。被拒绝的请求没有改评最近一场。
- M4 联合复测中，`--reports` 核对旧成绩、切换版本和离线导出，`--evidence` 核对两题同句、原句跳转和回听。`--delivery` 只改变语音停顿，在两条通道都测到 380 与 580 毫秒，完整评分请求保持一致，两场内容分同为 86。`--rescore` 覆盖上表。详情、历史摘要、离线清单与本场的成功报告一致。

按[切片 27](#切片-27-和-m1-验收记录)准备 Playwright，系统需有 `sqlite3` 与 `unzip`。在仓库根目录执行下列命令。普通与基线构建各 9 个 Go 包、6 包专项、两种构建的静态检查与编译、UI 检查和构建、脚本检查、17 项基线测试、60 轮合成记录复算及 13 组双通道浏览器场景均通过。

```sh
(cd core && go test -race -shuffle=on -count=5 ./...)
(cd core && go test -race -shuffle=on -count=1 -tags=baseline ./...)
(cd core && go test -race -shuffle=on -count=20 -run '^Test(Score|StoreScore|ScoringRoute|TransportScore|TransportScoring|TransportOverlappingScores|SessionExport|SessionDeletion|AnswerAudio|Segmenter|ReviewLegacy|TransportFinalization|Evidence|Question|Delivery|SessionDelivery)' ./cmd/core ./internal/analysis ./internal/audio ./internal/model ./internal/storage ./internal/transport)
(cd core && go vet ./... && go vet -tags=baseline ./... && go build ./... && go build -tags=baseline ./...)
(cd ui && node_modules/.bin/biome check . && node_modules/.bin/tsc -b && node_modules/.bin/vite build)
ui/node_modules/.bin/biome check --config-path=ui scripts/
node --test --test-reporter=dot scripts/baseline/report.test.cjs
node scripts/measure-baseline.cjs --report docs/measurements/paired-playback.json
node scripts/verify-m1.cjs
for flag in --practice --opening --context --sentences --review --answer-audio --export --deletion --reports --evidence --delivery --rescore
do
  node scripts/verify-m1.cjs "$flag" || exit 1
done
```

M4 在上述本机范围内通过验收。使用合成音频，没有调用付费服务或使用真人录音和物理音频设备。实际模型的建议质量、真实设备听感和 [#34](https://github.com/Tao31415/ainterview/issues/34) 第 5 项真实提速仍待测。

## M5　同题重练

从原报告选中一道题或一次追问，使用原问题和原评分维度开启独立会话。重练保留自己的回答和报告，练习者可以并列回听两次回答，查看同一维度的依据、分差和改进建议。

**阶段验收**　从 M3 示例中仅重练“技术选型”。评分条件相同才计算该题的分差，禁止把重练分与原场总分相减。维度、权重、标准、模型不一致或依据未知时，保留并列内容并解释不可比原因。删除原场后，重练仍可独立查看，原场引用、关联和比较结果全部移除。

### 切片 41 从选定报告重练一道题

[工单 #43](https://github.com/Tao31415/ainterview/issues/43) 对应用户故事 37–38。基点为 [PR #69](https://github.com/Tao31415/ainterview/pull/69) 合入 `main` 的 `cea2ffc`。见[操作步骤](../README.md#只重练一道题)和[开场与关联规则](adr/0043-question-retake.md)。

**2026-12-30 本机验收**　临时数据库、真实 Core 与 Vite、Chromium 161.0.8219.4 和回环模拟服务，Opus、PCM 两条通道分别从空目录运行。以下分数由模拟服务指定，仅用于区分各版和验证数据归属。

| 操作 | 观察结果 |
| --- | --- |
| 原场问项目背景，再追问「技术选型时，为什么选 SQLite？」 | 第 1 版 90 分。修改题库、权重和标准后重跑得到第 2 版 78 分 |
| 选第 1 版追问，取消后再确认语音重练 | 只播报原追问，权重 0。普通重复开始、刷新和重启后仍为同一场，首题只有一条 |
| 用合成语音回答，再补一条文字 | 两段归入同一题，语音可用。评分请求只有新题和两段新回答，独立报告 82 分。重启后原场详情未变 |
| 从第 2 版选项目背景，用文字重练 | 采用新标准，权重 0.7，独立报告 88 分。未调用开场生成或播报 |
| 再练原追问，模拟合成失败后重试播报，未作答即结束 | 沿用原会话编号，仅一条首题，无评分。删除原场后，已完成的语音重练仅移除来源关联，其他详情保持不变 |

Core 专项覆盖来源与版本不匹配、题面缺失或不一致、维度条件不全、过期请求、两个页面争用、收尾期间拒绝、重启后重复请求和已删除目标。375 像素宽度下核对窗口与页面无横向溢出。

按[切片 40](#切片-40-指定会话重跑评分与-m4-验收)执行完整回归，并在仓库根目录补充下列检查。全部浏览器脚本仅使用合成信号与本机模拟服务。未测真实设备与外部服务。两次回答的对照和分差属于切片 42，M5 联合验收属于切片 43。

```sh
(cd core && go test -race -shuffle=on -count=20 -run '^Test(Retake|TransportFinalizationWithoutAnyUsableAnswer)' ./cmd/core ./internal/transport)
node scripts/verify-m1.cjs --retake
```

### 切片 42 对照同题的两次回答与评分依据

[工单 #44](https://github.com/Tao31415/ainterview/issues/44) 对应用户故事 39–40。基于 [PR #70](https://github.com/Tao31415/ainterview/pull/70) 合入 `main` 的 `e905065`。在重练详情打开[对照两次回答](../README.md#对照两次回答)，版本选择和不可比原因见[对照规则](adr/0044-retake-comparison.md)。

**2026-12-30 本机验收**　真实 Core、Vite、Chromium 161.0.8219.4、临时 SQLite 和回环模拟服务。以下分数由模拟服务指定，Opus 与 PCM 分别从空目录执行。

| 操作 | 核对结果 |
| --- | --- |
| 原场先问项目背景，再追问技术选型。只重练追问 | 整场 90 和 86 均未参与计算。取舍维度 `depth` 从 70 到 82，显示 +12。原场其他问题的回答、建议均未带入 |
| 两侧引用相同的「断网也能查题」 | 分别高亮各自发言，实际渲染的声音分别为 440 Hz 和 880 Hz，包含段内停顿。重练另有文字补充。切换播放无混音 |
| 原场重跑到第 2 版，整场 92，本题 78 | 仍按第 1 版显示 +12。主动选择第 2 版后显示 +4，重启和刷新后保留。重练的开场来源仍为第 1 版 |
| 改标准后重跑重练场，整场 95，本题 91 | 对照仍为 +4。改选重练第 2 版后两侧仍可阅读，提示标准不同，无分差。切回第 1 版恢复 +4。375 像素宽度下页面和窗口不溢出 |
| 从其他页面只删原场录音，再只删重练录音 | 第一次删除时另一侧正在播放的 880 Hz 原声完整播完。第二次停止对应回听，文字和 +4 保留，报告未改变。删除原场后对照窗口关闭、来源移除 |

Core 专项另测两道同文追问、错误版本、跨场、维度顺序、零分与负分差、逐项改变或移除评分条件、待确认、错引、伪造引文和不适用。两项中一项证据不足时只显示另一项分差。任一项标准不一致时两项均不计算。

按[切片 40](#切片-40-指定会话重跑评分与-m4-验收)和[切片 41](#切片-41-从选定报告重练一道题)执行前序回归，另在仓库根目录执行下列检查。浏览器均使用合成信号，没有调用付费服务或验证物理设备。多次重练的独立删除与 M5 联合验收留到切片 43。

```sh
(cd core && go test -race -shuffle=on -count=20 -run '^TestCompare' ./cmd/core)
node scripts/verify-m1.cjs --compare
```

### 切片 43 删除后保留独立重练与 M5 验收

[工单 #45](https://github.com/Tao31415/ainterview/issues/45) 对应用户故事 41–42。基点为 [PR #71](https://github.com/Tao31415/ainterview/pull/71) 合入 `main` 的 `84e1ba6`。见[删除操作](../README.md#删除本机练习资料)和[直接关联的保留规则](adr/0045-retake-deletion.md)。

**2026-12-30 本机验收**　使用临时 SQLite、真实 Core 和 Vite、Chromium 161.0.8219.4 及回环模拟服务。Opus 和 PCM 分别从空目录执行。A 先问项目背景，再追问技术选型。B、C 均从 A 第 1 版报告只重练这道追问。分数由模拟服务指定。

| 操作 | 核对结果 |
| --- | --- |
| A 本题 70，B 本题 82，随后 A 重跑到 78 | B 默认仍为 +12。主动选择 A 第 2 版后为 +4，重启保留。整场总分未参与计算 |
| 从旧版再练得到 C，本题 76 | C 默认 +6，选 A 第 2 版后为 −2。B 仍为 +4。分别取消删除 C 和 A，未发删除请求，三场详情及两组对照均未变化 |
| 删除 C | A、B 的详情和对照保留，分别回听到 440 Hz 和 880 Hz。两场导出清单均无 C。C 的详情、原声、导出和原对照不可用 |
| 第二页正在读 B，第一页删除 A，再放行第二页旧响应 | 修正前来源重新出现。修正后 B 仍显示自己的 86 分报告，没有原场来源和对照入口。读取和保存旧对照均返回 404 |
| 重启 Core 并重新加载 | 历史仅剩 B。与删除前相比，B 详情只移除了来源。375 像素下可回听 880 Hz 原声。实际下载的 ZIP 含一道追问、语音回答和文字补充、独立报告及一个 WAV，音频与删除前逐字节相同，断网可播放 |

Core 另测从 B 的报告继续重练 D，直接删除 A 时 B、C 同时解除来源，D 与 B 的对照和 B 的导出在重启前后保持不变。

**M5 联合复测**　按[切片 40](#切片-40-指定会话重跑评分与-m4-验收)执行全量回归，再执行下列命令。覆盖原题面和开场版本、逐项修改或移除维度、权重、标准和模型、证据缺失、两侧原句定位、单删录音及整场删除。在本机范围内，M5 通过验收。16 组浏览器场景在两条通道均通过。真实设备、付费服务和实际模型建议质量均未验证。

```sh
(cd core && go test -race -shuffle=on -count=20 -run '^Test(Retake|Compare)' ./cmd/core)
node scripts/verify-m1.cjs --retake
node scripts/verify-m1.cjs --compare
node scripts/verify-m1.cjs --retake-deletion
```

## M6　macOS 交付

本机启动器负责启动或复用 Core，并在浏览器打开 UI。把配置、数据库与录音放在升级不会覆盖的用户数据目录，提供首次配置引导和可理解的启动失败提示。

**阶段验收**　在没有 Go、Node.js 和 pnpm 的干净 macOS 环境中首次启动，选择模型，完成一场练习、回听、重跑评分和同题重练。重复启动不产生第二个 Core。升级后能读取原配置、会话、录音和历次报告。保留源码开发入口。

### 切片 44 macOS 本机启动器与首次使用

[工单 #46](https://github.com/Tao31415/ainterview/issues/46) 对应用户故事 43–44。基点为 [PR #72](https://github.com/Tao31415/ainterview/pull/72) 合入 `main` 的 `9f69c76`。参见[安装和首次配置](../README.md#macos-安装版)以及[启动、复用与失败恢复](adr/0046-macos-launcher.md)。

**2026-12-30 本机复测**　在 macOS 27.3 arm64、Chromium 161.0.8219.4 上使用真实应用包、临时用户目录、回环模型和合成音频。分别以 Opus 和 PCM 回退通道运行。测试控制程序和浏览器由开发机提供。

| 操作 | 观察结果 |
| --- | --- |
| 从 ZIP 解压应用，核对签名和可执行文件 | 本地签名校验通过，二进制与构建输出相同。禁止应用执行子进程、读取仓库和开发工具目录，清空开发工具搜索路径后，两条通道各启动 5 次，均符合预期 |
| 先让其他服务返回 200 和 `ok`，再释放端口并同时启动两次 | 首次拒绝连接，未创建应用数据目录。重试后只有一个进程保持服务，另一个返回同一地址并退出。不同协议、其他用户目录、重定向和同目录另一端口另有 Core 用例 |
| 从空配置开始练习 | 375 像素宽度下「设置对话模型」可重新展开并聚焦模型配置。保存并检查模型后开始会话，模拟输入 440 Hz 语音，收到转录、追问及 88 分报告 |
| 练习中再次启动，打开第二页，再重启 | 原页控制，第二页显示同一编号且不能发送或结束。只开场一次、送评一次。重启后历史仅此一场，仍为 88 分 |
| 端口一直不响应、配置损坏、浏览器不可用 | 实际等待 15 秒后提示超时，释放端口后在同一端口启动成功。损坏配置修复后可重试。浏览器失败由注入打开命令错误验证，提示包含手动访问地址 |
| 原生重复打开与源码开发 | 临时测试包用地址接收程序替代系统浏览器打开命令。LaunchServices 再次打开时由原进程交出相同地址，强制开启另一实例后仅原进程保留。另以两个 `pnpm dev` 先后启动、复用同一临时 Core，均能加载 UI 和连接双工通道，退出后自启的 Core 停止 |

在仓库根目录按[切片 27](#切片-27-和-m1-验收记录)准备浏览器依赖，按[切片 40](#切片-40-指定会话重跑评分与-m4-验收)和[切片 43](#切片-43-删除后保留独立重练与-m5-验收)保留前序回归。以下命令验证本次新增路径。

```sh
(cd core && go test -race -shuffle=on -count=20 -run '^TestDesktop' ./cmd/core)
bash scripts/build-macos.sh
node scripts/verify-macos.cjs
```

完整回归通过。普通和基线构建各 9 个 Go 包通过竞态测试，6 包专项 20 轮通过。静态检查、编译、Biome、TypeScript、Vite、17 项基线测试、60 轮样本复算及 16 组双通道浏览器回归均通过。

另用 `git archive` 导出源码。pnpm 12.29.0 最初因两个构建权限仍是占位值而返回 `ERR_PNPM_IGNORED_BUILDS`。按原有白名单明确允许 Biome 和 esbuild 后，依赖缓存齐全时 `pnpm install --offline --frozen-lockfile` 成功。干净源码构建的可执行文件与工作区版本逐字节一致，安装版两条通道和 9 个 Go 包再次通过。

脚本从临时目录以 `--no-browser` 启动安装版，用独立的 Chromium 验证页面，支持将解压后的应用路径作为第一个参数。运行时限制文件读取和子进程、原生重复打开、15 秒超时、源码启动为单独复测项。手工检查默认浏览器时，双击应用，确认出现菜单栏「面试」及练习页。练习期间再次打开应用，确认原页仍有控制权，再关闭页面并从菜单栏重新打开。

这台 Mac 已安装开发工具。本次未在全新 Mac 上验证隔离下载、系统默认浏览器和全流程安装升级，也未使用真实麦克风或付费模型。旧数据迁移和干净环境验收分别由切片 45、46 接续。

### 切片 45 升级保留用户资料与迁移重试

[工单 #47](https://github.com/Tao31415/ainterview/issues/47) 对应用户故事 45–46。基点为 [PR #73](https://github.com/Tao31415/ainterview/pull/73) 合入 `main` 的 `4f249f1`。详见[升级与恢复](../README.md#升级与恢复)和[资料识别及启用顺序](adr/0047-macos-profile-upgrade.md)。

**本机验收**　在 macOS 27.3 arm64 上使用临时 HOME、独立端口、Chromium 161.0.8219.4、本机模拟服务和合成音频。安装版从 0.1.0 升到 0.2.0。下表区分随仓库提供的回归和独立复测。

| 场景 | 结果 |
| --- | --- |
| 首版副本 | 用首版 `3ee3a9e` 的 Store 写入两条消息、合成 PCM 和同场 61、72 分。升级前旧库只剩 72 分与维度 73 分。升级和重启后仍只保留这一版，旧角色已导入，模型、权重和录音位置未补造 |
| 两版安装包，Opus 和 PCM | 两套练习配置，原场第 1、2 版和一次保留的重练。删掉另一场重练，再只删原场录音。旧版运行时拒绝复用。升级和重启后完整历史、原文、三版报告与对照响应保持一致。重练仍来自原场第 1 版，选中原场第 2 版，分差 +4 |
| 回听和导出 | 两次启动均从对照窗口检出重练的 880 Hz 原声。下载 ZIP，清单与升级前一致，WAV 逐字节相同。原场无可导出语音，已删重练与其对照仍返回 404 |
| 失败和恢复 | 目录设为只读时启动失败并提示检查权限，恢复后重试成功。另在副本数据库出现后向安装版发送 SIGKILL，未启用半成品。重试、重启各读到 481 个不同会话编号和原 72 分，原文件校验值未变 |
| Core 回归 | 检查未写回的 WAL、遗留工作目录、取消、两份来源、空库、缺表、错误引用和录音链接。已删除资料的同名残留未带入，未结束会话原声继续追加且旧文件不变。已启用目录遗失时拒绝导回旧资料 |

**复测**　按[切片 27](#切片-27-和-m1-验收记录)准备 Playwright，沿用[切片 40](#切片-40-指定会话重跑评分与-m4-验收)与[切片 43](#切片-43-删除后保留独立重练与-m5-验收)的回归。下列命令从切片 44 合并点另建旧安装包，测试使用临时用户目录。需要系统 `unzip`。第二个应用参数用于额外执行升级场景，省略时只运行新安装回归。切片 46 在两种用法下均增加了完整练习。

```sh
previous="$(mktemp -d)"
git archive 4f249f1 | tar -xf - -C "$previous"
(cd "$previous" && pnpm install --frozen-lockfile && bash scripts/build-macos.sh)
(cd core && go test -race -shuffle=on -count=20 -run '^TestDesktop' ./cmd/core)
bash scripts/build-macos.sh
node scripts/verify-macos.cjs "dist/AI 面试机.app" "$previous/dist/AI 面试机.app"
```

首版 Store 生成、进程强制中断和原件校验为独立复测。随仓库的 Go 测试以首版表结构和独立临时目录覆盖升级、重试和恢复。未使用私人练习资料、真实麦克风或付费服务。无开发工具的干净 Mac、下载隔离和系统默认浏览器仍由切片 46 验收。

### 切片 46 安装版完整练习与源码入口

[工单 #48](https://github.com/Tao31415/ainterview/issues/48) 对应[总规格 #24](https://github.com/Tao31415/ainterview/issues/24) 的故事 47–48。基点是 [PR #74](https://github.com/Tao31415/ainterview/pull/74) 合入 `main` 的 `1245963`。**M6 仍待干净 Mac 和真实音频验收。** [实机验收清单](macos-acceptance.md)列出独立测试账户、安装介质、操作顺序和记录模板。

**2026-12-30 开发机复测**　macOS 27.3 arm64，Chromium 161.0.8219.4。从本地 ZIP 解压并验签，用独立的临时 HOME、回环端口及模拟模型运行。安装版进程使用 `--no-browser` 和空的开发工具搜索路径，测试程序在开发机启动静音 Chromium。分数和转录由模拟服务指定，输入为合成音频。

| 检查 | 开发机观察 |
| --- | --- |
| 新装和升级 | Opus、PCM 分别从空目录运行 0.2.0 后重启，再另起空目录用 0.1.0 完成同一套练习并升级到 0.2.0。版本取自两个包的 Info.plist |
| 首次配置和 A 场 | 选择兼容服务并检查模型与设备。首题播报时发言，已排队音源停止。两段语音和一行文字归入项目背景，另一段语音归入技术选型追问。末段识别挂起时页面显示收尾中，放行前未评分，放行后末句只送评一次 |
| B 场和 A 场重跑 | B 用文字作答，得到 83 分。重跑 A 后，第一版 90 分和第二版 92 分均可查看。两次送评的原文顺序一致，B 详情未变 |
| 只重练追问 | C 从 A 第一版重练。只送评原追问和新回答，独立总分 86。该题维度从 70 到 82，显示 +12。选 A 第二版后从 78 到 82，显示 +4，重练来源仍是第一版 |
| 重启和升级前后复盘 | 3 场、4 版报告、模型与练习配置、复盘归属、重练来源和对照选版一致。第一版「本机查询」跳到追问回答。A 的三段与 C 的一段分别检出 440、880、440、880 Hz 及段内停顿。文字无音频控件。4 份 WAV 逐字节相同，升级后再次重启仍一致 |
| 启动和删除边界 | 另用[切片 44](#切片-44-macos-本机启动器与首次使用)与[切片 45](#切片-45-升级保留用户资料与迁移重试)的独立样本核对端口冲突后重试、并发复用、第二页只读、只读目录恢复、原场只删录音、删除另一场重练和离线导出。已删内容未重新出现 |

**源码开发**　只设 `CORE_ADDR` 时，原有健康检查和代理会分别访问指定端口与 8787。Vite 在等待 Core 启动时被关闭，也可能留下编译中的子进程。现在[代理与探测共用地址，退出清理提前注册](adr/0020-vite-ensure-core-on-ui-start.md)。用一个延迟就绪的测试进程验证中途退出。再用 `pnpm dev` 实际拉起 `go run ./cmd/core`，修改临时模型和练习配置。第二个 Vite 通过 `CORE_TARGET` 复用，显示同一配置和只读会话。关闭第二个 Vite 后，第一页仍能作答并得到唯一一份 87 分报告。关闭第一个 Vite 后，所启动的 Core 停止。

**复测**　开发机先按[切片 27](#切片-27-和-m1-验收记录)准备 Playwright。保留[切片 40](#切片-40-指定会话重跑评分与-m4-验收)、[切片 43](#切片-43-删除后保留独立重练与-m5-验收)的回归与 `TestDesktop` 专项。下面从仓库根目录构建两个版本，并在临时目录解压。省略第二个应用参数时只验证新装、练习和重启。

```sh
set -e
work="$(mktemp -d)"
mkdir "$work/old" "$work/from" "$work/to"
git archive 4f249f1 | tar -xf - -C "$work/old"
(cd "$work/old" && pnpm install --frozen-lockfile && bash scripts/build-macos.sh)
pnpm install --frozen-lockfile
bash scripts/build-macos.sh
archive="ainterview-macos-$(go env GOARCH).zip"
ditto -x -k "$work/old/dist/$archive" "$work/from"
ditto -x -k "dist/$archive" "$work/to"
node scripts/verify-macos.cjs "$work/to/AI 面试机.app" "$work/from/AI 面试机.app"
(cd core && go build ./...)
node scripts/verify-source.cjs
```

安装版和源码入口各自使用独立资料。验收脚本不需要个人模型凭据或私人录音。待测项包括无开发工具的 macOS、下载隔离、系统默认浏览器与菜单栏的真实交互、物理麦克风和扬声器。未做 Developer ID 签名、公证或发布。

## 暂缓项

先用现有模型适配层和浏览器完成上述路径。简历与职位描述解析、按薄弱项自动换题、多场趋势、双方原声回放、原生实时语音模型及 Windows、Linux 安装包另行评估。录音回听质量、同题重练的实际使用情况和安装反馈将作为后续排序依据。
