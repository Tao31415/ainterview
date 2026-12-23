# 评分结果采用推送+查询双通道，重跑每会话保留最新

评分在 `session.end` 后异步执行，完成时 Core 通过 WebSocket 推送 `score.result`；同时提供只读 `GET /score` 返回最近一场已评分会话的最新结果（无评分返回 404），供页面加载或错过事件时恢复。UI 展示最近一场已结束会话的总分、各维度分、会话 ID 与评分时间，首版不做历史列表。用户可通过 `score.rerun` 重评最近一场已结束会话（使用当前加载的模型与 rubric，rubric 变更需重启 Core）。重跑后每个会话仅保留最新一次评分：`SaveScore` 在同一事务内删除该会话旧的 `scores`/`dimension_scores` 再写入，避免维度混叠且无需 schema 迁移；历次评分历史留待后续。
