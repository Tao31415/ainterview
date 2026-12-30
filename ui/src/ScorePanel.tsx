import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useAnswerPlayback } from "./AnswerAudio";
import { FinalizationNotice } from "./FinalizationNotice";
import { type Review, type ReviewMessage, ReviewPanel } from "./ReviewPanel";
import type { Envelope, Finalization, PracticeConfig } from "./transport";

interface ScoreState {
  session_id: string;
  score_status?: "scoring" | "success" | "skipped" | "failed";
  score_attempt?: number;
  score_error?: string;
}

interface SessionSummary extends ScoreState {
  ended_at: number;
  overall: number | null;
  scored: boolean;
  practice_config: PracticeConfig | null;
}

interface SessionDetail extends ScoreState {
  review?: Review;
  finalization?: Finalization;
  practice_config: PracticeConfig | null;
  messages: ReviewMessage[];
  score: {
    overall: number;
    dimensions: { name: string; score: number }[];
    created_at: number;
  } | null;
}

async function queryHistory<T>(path: string, signal: AbortSignal): Promise<T> {
  const response = await fetch(path, { signal });
  if (!response.ok) throw new Error("无法读取历史，请检查 Core 连接。");
  return response.json();
}

const selectionKey = "ainterview.selectedSession";
// Some browser profiles disallow site storage. Keep in-tab selection usable
// even when it cannot survive a page reload.
function storedSelection() {
  try {
    return sessionStorage.getItem(selectionKey) ?? "";
  } catch {
    return "";
  }
}

const historyKey = ["sessions"];
const detailKey = (id: string) => ["session", id];

// Treat socket events as notifications. Re-read the committed state by ID
// even for a late error, and cancel any stale in-flight initial HTTP read.
export function useScoreUpdates() {
  const client = useQueryClient();
  const [requestError, setRequestError] = useState<{
    id: string;
    message: string;
  }>();
  async function refresh(queryKey: string[]) {
    await client.cancelQueries({ queryKey });
    await client.invalidateQueries({ queryKey });
  }
  function update(id?: string, rejection?: string) {
    void refresh(historyKey);
    void refresh(id ? detailKey(id) : ["session"]);
    if (!id) setRequestError(undefined);
    else if (rejection) setRequestError({ id, message: rejection });
    else setRequestError((old) => (old?.id === id ? undefined : old));
  }
  return { update, requestError };
}

function statusLabel(item: ScoreState) {
  switch (item.score_status) {
    case "scoring":
      return "评分中";
    case "success":
      return "评分完成";
    case "skipped":
      return "无需评分";
    case "failed":
      return "评分失败";
    default:
      return "暂无评分记录";
  }
}

interface Props {
  audioBusy: boolean;
  endedId: string;
  connected: boolean;
  send: (env: Envelope) => void;
  requestError?: { id: string; message: string };
}

export function ScorePanel({
  endedId,
  connected,
  send,
  requestError,
  audioBusy,
}: Props) {
  const [selectedId, setSelectedId] = useState(storedSelection);
  const id = selectedId || endedId;
  const player = useAnswerPlayback(id, audioBusy);
  function select(id: string) {
    player.stop();
    setSelectedId(id);
    try {
      sessionStorage.setItem(selectionKey, id);
    } catch {
      // Selection still lives in React state.
    }
  }
  const sessions = useQuery({
    queryKey: historyKey,
    queryFn: ({ signal }) =>
      queryHistory<SessionSummary[]>("/sessions", signal),
  });
  const history = sessions.data ?? [];
  const detail = useQuery({
    queryKey: detailKey(id),
    queryFn: ({ signal }) =>
      queryHistory<SessionDetail>(
        `/sessions/${encodeURIComponent(id)}`,
        signal,
      ),
    enabled: !!id,
    retry: false,
  });
  const current = detail.data;
  const score = current?.score;
  const failed = current?.score_status === "failed";
  const canRerun = current?.score_status === "success" && id === endedId;

  return (
    <section className="panel">
      <div className="section-heading">
        <h2>面试评分</h2>
        {selectedId && (
          <button type="button" onClick={() => select("")}>
            关闭历史详情
          </button>
        )}
      </div>
      <div className="score" data-testid="score-panel">
        {!id ? (
          <p className="hint" data-testid="score-empty">
            会话结束后在这里查看评分，练习期间也可选择历史会话。
          </p>
        ) : detail.isError ? (
          <p className="error">
            无法读取本场评分。{" "}
            <button type="button" onClick={() => void detail.refetch()}>
              重新加载
            </button>
          </p>
        ) : !current ? (
          <p>评分加载中…</p>
        ) : (
          <div data-testid={selectedId ? "history-detail" : "current-score"}>
            <div className="session-label">
              <span>
                {selectedId ? "历史会话" : "最近结束"} {id}
              </span>
              <strong aria-live="polite" data-status={current.score_status}>
                {statusLabel(current)}
              </strong>
            </div>
            {current.practice_config ? (
              <details
                key={`practice-${id}`}
                className="practice-snapshot"
                data-testid="session-practice-config"
              >
                <summary>开场配置 · {current.practice_config.name}</summary>
                <p>
                  面试官角色为 {current.practice_config.persona || "默认面试官"}
                </p>
                <h4>评分维度</h4>
                {current.practice_config.rubric.length ? (
                  <ul>
                    {current.practice_config.rubric.map((dimension) => (
                      <li key={dimension.name}>
                        {dimension.name}（权重 {dimension.weight}）{" "}
                        {dimension.criteria}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p>仅评总分</p>
                )}
                <h4>题目库</h4>
                <p>
                  {current.practice_config.question_bank?.join("\n") ||
                    "未设置题目"}
                </p>
              </details>
            ) : (
              <p className="note" data-testid="session-practice-config">
                练习配置未知（旧会话缺少快照）
              </p>
            )}
            {selectedId || current.finalization?.missing?.length ? (
              <FinalizationNotice info={current.finalization} />
            ) : null}
            {current.score_status === "skipped" && (
              <p data-testid="score-empty">没有有效回答，无需评分。</p>
            )}
            {failed && (
              <p className="error" data-testid="score-error">
                {current.score_error}
              </p>
            )}
            {score && (
              <>
                <p className="score-overall" data-testid="score-overall">
                  {current.score_status !== "success" && "上次有效"}总分：
                  {score.overall.toFixed(1)}
                </p>
                {score.dimensions.length > 0 && (
                  <ul className="score-dimensions">
                    {score.dimensions.map((dimension) => (
                      <li key={dimension.name} className="score-row">
                        <span>{dimension.name}</span>
                        <span>{dimension.score.toFixed(1)}</span>
                      </li>
                    ))}
                  </ul>
                )}
                <p className="note">
                  评分时间 {new Date(score.created_at).toLocaleString()}
                </p>
              </>
            )}
            {(failed || canRerun) && (
              <div className="actions">
                <button
                  type="button"
                  disabled={!connected}
                  onClick={() =>
                    send({
                      type: failed ? "score.retry" : "score.rerun",
                      data: {
                        session_id: id,
                        score_attempt: current.score_attempt,
                      },
                    })
                  }
                >
                  {failed ? "重试评分" : "重新评分"}
                </button>
                <span className="hint">
                  {failed
                    ? "沿用本次评分的模型和维度"
                    : current.practice_config
                      ? "使用当前模型和本场开场维度，成功后替换本场分数"
                      : "使用当前模型和首版配置中的维度，成功后替换本场分数"}
                </span>
              </div>
            )}
            {requestError?.id === id && (
              <p className="error" role="alert">
                {requestError.message}
              </p>
            )}
            {current.review ? (
              <ReviewPanel
                key={id}
                player={player}
                id={id}
                review={current.review}
                messages={current.messages}
              />
            ) : (
              selectedId && (
                <ul className="history-messages">
                  {current.messages.map((message) => (
                    <li key={message.id}>
                      <span className="turn-role">
                        {message.role === "user" ? "我" : "面试官"}
                      </span>{" "}
                      <span>{message.text}</span>
                    </li>
                  ))}
                </ul>
              )
            )}
          </div>
        )}
        <h3>历史会话</h3>
        {sessions.isError ? (
          <p className="error">
            历史加载失败。{" "}
            <button type="button" onClick={() => void sessions.refetch()}>
              重新加载
            </button>
          </p>
        ) : history.length === 0 ? (
          <p className="note">
            {sessions.isPending ? "正在读取历史…" : "暂无历史会话"}
          </p>
        ) : (
          <ul className="history-list">
            {history.map((item) => (
              <li key={item.session_id}>
                <button
                  type="button"
                  className="history-item"
                  aria-pressed={selectedId === item.session_id}
                  title={`会话 ${item.session_id}`}
                  onClick={() => select(item.session_id)}
                >
                  <span>
                    {new Date(item.ended_at).toLocaleString()} ·{" "}
                    {item.session_id.slice(-6)} ·{" "}
                    {item.practice_config?.name ?? "配置未知"}
                  </span>
                  <span data-status={item.score_status}>
                    {item.scored &&
                    item.overall != null &&
                    item.score_status === "success"
                      ? `总分 ${item.overall.toFixed(1)}`
                      : statusLabel(item)}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  );
}
