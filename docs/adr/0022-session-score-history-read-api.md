# 评分历史通过只读 `/sessions` 提供，评分仍每会话保留最新

新增只读 `GET /sessions` 列出已结束会话及其最新评分摘要（`session_id`/`started_at`/`ended_at`/`overall`/`scored`，按结束时间倒序）；`GET /sessions/{id}` 返回该会话完整转录与最新评分（无评分时 `score` 为 `null`）。UI 在评分面板展示历史会话列表，点击可查看对应转录与评分，不切换当前活跃对话。每会话仍仅保留最新一次评分（ADR 0018），历史评分版本留待后续。
