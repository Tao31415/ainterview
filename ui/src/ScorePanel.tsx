import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import { useAnswerPlayback } from "./AnswerAudio";
import { CompareAnswers, invalidateComparisons } from "./CompareAnswers";
import { DeliveryPanel } from "./DeliveryPanel";
import { FinalizationNotice } from "./FinalizationNotice";
import type { Citation } from "./QuestionFeedback";
import { Rescore } from "./Rescore";
import { type RetakeControls, RetakeOrigin } from "./Retake";
import { type Review, type ReviewMessage, ReviewPanel } from "./ReviewPanel";
import { type ScoreReport, ScoreReports } from "./ScoreReports";
import {
  type Cleanup,
  SessionDeletion,
  deleteMaterials,
} from "./SessionDeletion";
import type {
  Envelope,
  Finalization,
  PracticeConfig,
  RetakeSource,
} from "./transport";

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
  retake?: RetakeSource;
  recording_deleted?: boolean;
  review?: Review;
  finalization?: Finalization;
  practice_config: PracticeConfig | null;
  messages: ReviewMessage[];
  reports: ScoreReport[];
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
  async function refresh(queryKey: readonly unknown[]) {
    await client.cancelQueries({ queryKey });
    await client.invalidateQueries({ queryKey });
  }
  function update(id?: string, rejection?: string) {
    void refresh(historyKey);
    invalidateComparisons(client, id);
    void refresh(id ? detailKey(id) : ["session"]);
    if (!id) setRequestError(undefined);
    else if (rejection) setRequestError({ id, message: rejection });
    else setRequestError((old) => (old?.id === id ? undefined : old));
  }
  function deleted({ session_id: id, scope }: Cleanup) {
    const queryKey = detailKey(id);
    invalidateComparisons(client, id, scope);
    void client.cancelQueries({ queryKey });
    void client.cancelQueries({ queryKey: historyKey });
    if (scope === "session") {
      // A detail fetched before the deletion can still contain this source.
      // An initial read has no cached data to tell us which source it uses.
      for (const [key, detail] of client.getQueriesData<SessionDetail | null>({
        queryKey: ["session"],
        fetchStatus: "fetching",
      })) {
        if (
          key[1] !== id &&
          (detail === undefined || detail?.retake?.session_id === id)
        )
          void refresh(key);
      }
      client.setQueryData(queryKey, null);
      client.setQueriesData<SessionDetail | null>(
        { queryKey: ["session"] },
        (d) => (d?.retake?.session_id === id ? { ...d, retake: undefined } : d),
      );
      client.setQueryData<SessionSummary[]>(historyKey, (rows) =>
        rows?.filter((row) => row.session_id !== id),
      );
    } else {
      client.setQueryData<SessionDetail | null>(
        queryKey,
        (data) =>
          data && {
            ...data,
            recording_deleted: true,
            messages: data.messages.map((m) =>
              m.audio ? { ...m, audio: { status: "deleted" as const } } : m,
            ),
          },
      );
      void client.invalidateQueries({ queryKey });
    }
    void client.invalidateQueries({ queryKey: historyKey });
    setRequestError((old) => (old?.id === id ? undefined : old));
  }
  return { update, requestError, deleted };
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
  retake: RetakeControls;
  onDeleted: (item: Cleanup) => void;
  audioBusy: boolean;
  endedId: string;
  connected: boolean;
  send: (env: Envelope) => void;
  requestError?: { id: string; message: string };
}

export function ScorePanel({
  retake,
  onDeleted,
  endedId,
  connected,
  send,
  requestError,
  audioBusy,
}: Props) {
  const [selectedId, setSelectedId] = useState(storedSelection);
  const id = selectedId || endedId;
  const player = useAnswerPlayback(id, audioBusy);
  const locator = useRef<(target?: Citation) => void>(null);
  const locate = useCallback(
    (target?: Citation) => locator.current?.(target),
    [],
  );
  function select(id: string) {
    player.stop();
    setNotice("");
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
  const pending = useQuery({
    queryKey: [...historyKey, "pending-cleanups"],
    queryFn: ({ signal }) =>
      queryHistory<Cleanup[]>("/sessions/pending-cleanups", signal),
  });
  const [deleting, setDeleting] = useState(false);
  const [notice, setNotice] = useState("");
  async function submit(item: Cleanup) {
    if (deleting) return;
    if (item.session_id === id) player.stop();
    setDeleting(true);
    setNotice("");
    try {
      const result = await deleteMaterials(item);
      if (result === "gone") {
        onDeleted({ ...item, scope: "session" });
        setNotice("本场已不在历史中。");
      } else {
        onDeleted(item);
        const message =
          result === "pending"
            ? "本机文件清理未完成，请在历史会话下重试。"
            : item.scope === "audio"
              ? "已删除本场录音。"
              : "已删除整场练习。";
        setNotice(`会话 ${item.session_id.slice(-6)} · ${message}`);
      }
    } catch (err) {
      void sessions.refetch();
      void pending.refetch();
      if (id) void detail.refetch();
      if (err instanceof TypeError)
        throw new Error("未收到删除结果，请重新连接后核对历史与清理状态。");
      throw err;
    } finally {
      setDeleting(false);
    }
  }
  const detail = useQuery({
    queryKey: detailKey(id),
    queryFn: async ({ signal }): Promise<SessionDetail | null> => {
      const response = await fetch(`/sessions/${encodeURIComponent(id)}`, {
        signal,
      });
      if (response.status === 404) return null;
      if (!response.ok) throw new Error("无法读取本场历史。");
      return response.json();
    },
    enabled: !!id,
    retry: false,
  });
  const current = detail.data;
  // A closed tab may have missed the notification. A 404 on reload also
  // clears the remembered selection instead of retrying an absent session.
  useEffect(() => {
    if (current !== null || !selectedId) return;
    setSelectedId("");
    try {
      sessionStorage.removeItem(selectionKey);
    } catch {
      // Site storage may be unavailable.
    }
  }, [current, selectedId]);
  const failed = current?.score_status === "failed";
  const hasAnswers = current?.review?.answers.some(
    (a) => a.state === "assigned" || a.state === "pending",
  );
  const endedAt = history.find((s) => s.session_id === id)?.ended_at;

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
        {notice && (
          <p className="note" aria-live="polite">
            {notice}
          </p>
        )}
        {!id || current === null ? (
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
            {current.retake && (
              <RetakeOrigin
                source={current.retake}
                question={current.messages[0]?.text}
              />
            )}
            {current.retake && current.reports.length > 0 && (
              <CompareAnswers
                key={`comparison-${id}`}
                id={id}
                source={current.retake.session_id}
                stop={player.stop}
                busy={audioBusy}
                connected={connected}
              />
            )}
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
            {current.score_status === "skipped" && !hasAnswers && (
              <p data-testid="score-empty">没有有效回答，无需评分。</p>
            )}
            {failed && (
              <p className="error" data-testid="score-error">
                {current.score_error}
              </p>
            )}
            <ScoreReports
              key={`reports-${id}`}
              reports={current.reports}
              retake={{
                ...retake,
                stop: player.stop,
                onStarted: () => select(""),
              }}
              reviewVersion={current.review?.version}
              locate={current.review ? locate : undefined}
              messages={current.messages}
              previous={current.score_status !== "success"}
            />
            {failed && (
              <div className="actions">
                <button
                  type="button"
                  disabled={!connected}
                  onClick={() =>
                    send({
                      type: "score.retry",
                      data: {
                        session_id: id,
                        score_attempt: current.score_attempt,
                      },
                    })
                  }
                >
                  重试评分
                </button>
                <span className="hint">
                  沿用失败时的模型、维度和发言归属。之后标为非回答的发言也可能再次发送。
                </span>
              </div>
            )}
            {requestError?.id === id && (
              <p className="error" role="alert">
                {requestError.message}
              </p>
            )}
            {current.review && (
              <DeliveryPanel
                key={`delivery-${id}`}
                id={id}
                review={current.review}
                messages={current.messages}
                deleted={!!current.recording_deleted}
              />
            )}
            {current.review &&
              !pending.data?.some((item) => item.session_id === id) && (
                <SessionDeletion
                  key={`delete-${id}-${!!current.recording_deleted}`}
                  id={id}
                  review={current.review}
                  scoring={current.score_status === "scoring"}
                  recordingDeleted={!!current.recording_deleted}
                  endedAt={endedAt}
                  deleting={deleting}
                  submit={submit}
                />
              )}
            {current.review ? (
              <ReviewPanel
                rescore={
                  current.score_status !== "scoring" &&
                  (current.score_status !== "skipped" || hasAnswers) && (
                    <Rescore
                      key={`${current.review.version}-${current.score_attempt ?? 0}`}
                      id={id}
                      attempt={current.score_attempt ?? 0}
                      review={current.review}
                      messages={current.messages}
                      endedAt={endedAt}
                      practiceId={current.practice_config?.id}
                      failed={failed}
                      connected={connected}
                      stop={player.stop}
                      send={send}
                    />
                  )
                }
                locator={locator}
                key={id}
                recordingDeleted={!!current.recording_deleted}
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
        {pending.isError && (
          <p className="error">
            无法检查未完成的清理。{" "}
            <button type="button" onClick={() => void pending.refetch()}>
              重新检查
            </button>
          </p>
        )}
        {pending.data?.map((item) => (
          <div className="cleanup" key={item.session_id}>
            <strong>
              清理未完成 · {item.scope === "audio" ? "只删录音" : "删除整场"}
            </strong>
            <p>
              会话 {item.session_id}{" "}
              的删除已生效，本机可能仍有残留文件。请检查存储和目录权限后按原范围重试。
            </p>
            <button
              type="button"
              disabled={deleting}
              onClick={() =>
                void submit(item).catch((e) =>
                  setNotice(
                    e instanceof Error ? e.message : "清理失败，请重试。",
                  ),
                )
              }
            >
              重试清理
            </button>
          </div>
        ))}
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
                    {item.scored && item.overall != null ? (
                      <>
                        {item.score_status !== "success" &&
                          `${statusLabel(item)} · 上次有效`}
                        总分 {item.overall.toFixed(1)}
                      </>
                    ) : (
                      statusLabel(item)
                    )}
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
