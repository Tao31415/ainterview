import { useLayoutEffect, useRef, useState } from "react";
import type { Review, ReviewMessage } from "./ReviewPanel";
import type { Envelope, PracticeConfig } from "./transport";

type Preview = {
  session_id: string;
  score_attempt: number;
  review_version: number;
  model: string;
  options: {
    source: string;
    name: string;
    rubric: PracticeConfig["rubric"];
    confirmation: string;
  }[];
};

type Props = {
  id: string;
  attempt: number;
  review: Review;
  messages: ReviewMessage[];
  endedAt?: number;
  practiceId?: string;
  failed: boolean;
  connected: boolean;
  stop: () => void;
  send: (env: Envelope) => void;
};

export function Rescore({
  id,
  attempt,
  review,
  messages,
  endedAt,
  practiceId,
  failed,
  connected,
  stop,
  send,
}: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const request = useRef<AbortController>();
  const [preview, setPreview] = useState<Preview>();
  const [error, setError] = useState("");
  const [source, setSource] = useState("");
  const option = preview?.options.find((item) => item.source === source);
  const eligible = review.answers.filter(
    (a) => a.state === "assigned" || a.state === "pending",
  );
  const pending = eligible.filter((a) => a.state === "pending").length;
  const text = new Map(messages.map((m) => [m.id, m.text]));
  const questions = new Map(review.questions.map((q) => [q.id, q.text]));

  // A new session, saved review or attempt remounts this component.
  useLayoutEffect(() => () => request.current?.abort(), []);

  function close() {
    request.current?.abort();
    dialog.current?.close();
    setPreview(undefined);
    setSource("");
    setError("");
  }

  async function open() {
    stop();
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    const { signal } = controller;
    setError("");
    if (!dialog.current?.open) dialog.current?.showModal();
    try {
      const response = await fetch(
        `/sessions/${encodeURIComponent(id)}/rescore`,
        { signal },
      );
      if (!response.ok) {
        if ([404, 409, 422].includes(response.status)) {
          const reason = await response.text();
          if (!signal.aborted) setError(reason);
          return;
        }
        throw new Error();
      }
      const data: Preview = await response.json();
      if (signal.aborted) return;
      if (
        data.session_id !== id ||
        data.score_attempt !== attempt ||
        data.review_version !== review.version
      ) {
        setError("本场资料已变化，请关闭窗口并重新加载本场。");
        return;
      }
      if (!data.options.length) {
        setError("请先保存一套练习配置，再选择评分标准。");
        return;
      }
      // Prefer the saved revision of this session's practice. A legacy
      // session without a snapshot requires an explicit choice.
      const preferred =
        data.options.find((o) => o.source === practiceId) ??
        data.options.find((o) => o.source === "opening");
      setSource(preferred?.source ?? "");
      setPreview(data);
    } catch {
      if (!signal.aborted) setError("无法读取评分条件，请检查 Core 连接。");
    }
  }

  function confirm() {
    if (!connected || !preview || !option || !dialog.current?.open) return;
    send({
      type: "score.rerun",
      data: {
        session_id: preview.session_id,
        score_attempt: preview.score_attempt,
        source: option.source,
        confirmation: option.confirmation,
      },
    });
    close();
  }

  if (!eligible.length)
    return <span className="hint">没有可重跑评分的回答。</span>;
  return (
    <>
      <button
        type="button"
        className="export-open"
        disabled={!connected}
        onClick={() => void open()}
      >
        重跑评分
      </button>
      <dialog
        className="export-dialog rescore-dialog"
        aria-labelledby="rescore-heading"
        ref={dialog}
        onCancel={close}
      >
        <header>
          <h3 id="rescore-heading">核对本次评分</h3>
          <button type="button" onClick={close}>
            取消重跑
          </button>
        </header>
        <div className="export-body">
          <p>会话 {id}</p>
          {endedAt && (
            <p className="note">结束于 {new Date(endedAt).toLocaleString()}</p>
          )}
          {error ? (
            <p className="error" role="alert">
              {error}
            </p>
          ) : !preview ? (
            <output>正在读取本场评分条件…</output>
          ) : (
            <>
              <div className="rescore-conditions">
                <p>
                  <strong>评分模型</strong> {preview.model || "未知"}
                </p>
                <label>
                  本次评分标准
                  <select
                    value={source}
                    onChange={(event) => setSource(event.target.value)}
                  >
                    {!source && (
                      <option value="" disabled>
                        请选择已保存的练习配置
                      </option>
                    )}
                    {preview.options.map((item) => (
                      <option key={item.source} value={item.source}>
                        {item.source === "opening" ? "本场开场" : "已保存"} ·{" "}
                        {item.name}
                      </option>
                    ))}
                  </select>
                </label>
                {option &&
                  (option.rubric.length ? (
                    option.rubric.map((d) => (
                      <div className="rescore-criterion" key={d.name}>
                        <strong>
                          {d.name} · 权重 {d.weight}
                        </strong>
                        <p>{d.criteria}</p>
                      </div>
                    ))
                  ) : (
                    <p>仅评总分</p>
                  ))}
              </div>
              <details>
                <summary>查看本次送评发言（{eligible.length} 段）</summary>
                {eligible.map((a) => (
                  <p key={a.message_id}>
                    <small>
                      发言 {a.message_id}
                      {a.question_id
                        ? ` · ${questions.get(a.question_id) ?? "题面待确认"}`
                        : " · 待确认"}
                    </small>
                    <br />
                    {text.get(a.message_id)}
                  </p>
                ))}
              </details>
              <p className="note">
                使用已保存的回答归属，排除非回答。面试官发言只作上下文，录音和表达分析不参与评分。
              </p>
              {pending > 0 && (
                <p className="export-notice">
                  {pending} 段发言待确认。计入整场评分，相关逐题评价暂缓。
                </p>
              )}
              {failed && (
                <p className="export-notice">
                  本次重跑将替代上一次失败的任务。要沿用失败时的条件，请取消并点「重试评分」。
                </p>
              )}
            </>
          )}
        </div>
        <footer>
          {error ? (
            <button type="button" onClick={() => void open()}>
              重新核对
            </button>
          ) : (
            <>
              <p className="note">
                {connected
                  ? "可能产生模型费用。成功后新增一版报告，已有报告和开场配置保持不变。"
                  : "双工通道已断开，请等待重连。"}
              </p>
              <button
                type="button"
                className="primary"
                disabled={!connected || !option}
                onClick={confirm}
              >
                确认重跑
              </button>
            </>
          )}
        </footer>
      </dialog>
    </>
  );
}
