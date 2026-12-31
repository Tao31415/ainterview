import { useQueryClient } from "@tanstack/react-query";
import {
  type ReactNode,
  type Ref,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { AnswerAudio, type AnswerPlayer, type Recording } from "./AnswerAudio";
import type { Citation } from "./QuestionFeedback";
import { SessionExport } from "./SessionExport";

export type ReviewMessage = {
  id: number;
  role: string;
  text: string;
  audio?: Recording;
};
type Question = {
  id: string;
  message_id: number;
  fragment?: boolean;
  text: string;
  kind: "question" | "followup" | "candidate";
  state: "active" | "pending" | "dismissed";
  start: number;
  end: number;
};
type Answer = {
  message_id: number;
  source: "voice" | "text" | "unknown";
  state: "pending" | "assigned" | "ignored";
  question_id?: string;
};
export type Review = {
  version: number;
  questions: Question[];
  answers: Answer[];
  fragments: { message_id: number; text: string }[];
};
type Edit = {
  action:
    | "assign"
    | "ignore"
    | "unassign"
    | "confirm"
    | "dismiss"
    | "restore"
    | "mark";
  message_id?: number;
  question_id?: string;
  kind?: string;
  fragment?: boolean;
  start?: number;
  end?: number;
};
type View = "逐题复盘" | "待确认" | "完整原文";
const source = { voice: "语音转录", text: "文字补充", unknown: "来源未知" };
const views: View[] = ["逐题复盘", "待确认", "完整原文"];

const textareaValue = (text: string) => text.replace(/\r\n?/g, "\n");

// The textarea counts CRLF as one LF. Restore the original UTF-16 offsets
// before slicing the preview and converting the selection to Core code points.
function originalOffset(text: string, selectionOffset: number) {
  let offset = selectionOffset;
  let crlf = text.indexOf("\r\n");
  while (crlf !== -1 && crlf < offset) {
    offset++;
    crlf = text.indexOf("\r\n", crlf + 2);
  }
  return offset;
}

function Extract({
  message,
  fragment,
  stage,
}: {
  message: ReviewMessage;
  fragment: boolean;
  stage: (edit: Edit, summary: string) => void;
}) {
  const field = useRef<HTMLTextAreaElement>(null);
  const [empty, setEmpty] = useState(false);
  const text = message.text;
  function mark(kind: "question" | "followup") {
    // Selection changes may still be queued when the button is clicked.
    if (!field.current) return;
    const { selectionStart, selectionEnd } = field.current;
    const whole = selectionStart === selectionEnd;
    const start = whole ? 0 : originalOffset(text, selectionStart);
    const end = whole ? text.length : originalOffset(text, selectionEnd);
    const chosen = text.slice(start, end);
    if (!chosen.trim()) {
      setEmpty(true);
      return;
    }
    setEmpty(false);
    stage(
      {
        action: "mark",
        message_id: message.id,
        fragment,
        kind,
        start: [...text.slice(0, start)].length,
        end: [...text.slice(0, end)].length,
      },
      `标为${kind === "followup" ? "追问" : "面试题"} · ${chosen}`,
    );
  }
  return (
    <details>
      <summary>从原文选取题面</summary>
      <p className="note">
        每次选中一道题，未选时使用整段。已确认的原题需先取消。
      </p>
      <textarea
        ref={field}
        readOnly
        aria-label="选取题面"
        rows={3}
        value={textareaValue(text)}
        onSelect={() => setEmpty(false)}
      />
      {empty && <p role="alert">题面不能只有空白，请重新选取原文。</p>}
      <div className="review-actions">
        <button type="button" onClick={() => mark("question")}>
          标为面试题
        </button>
        <button type="button" onClick={() => mark("followup")}>
          标为追问
        </button>
      </div>
    </details>
  );
}

export function ReviewPanel({
  rescore,
  locator,
  recordingDeleted,
  player,
  id,
  review,
  messages,
}: {
  rescore: ReactNode;
  locator: Ref<(target?: Citation) => void>;
  recordingDeleted: boolean;
  player: AnswerPlayer;
  id: string;
  review: Review;
  messages: ReviewMessage[];
}) {
  const client = useQueryClient();
  const [view, setView] = useState<View>("逐题复盘");
  const [draft, setDraft] = useState<{
    edit: Edit;
    summary: string;
    version: number;
  }>();
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const active = review.questions.filter((q) => q.state === "active");
  const pending = review.questions.filter((q) => q.state === "pending");
  const removed = review.questions.filter((q) => q.state === "dismissed");
  const unresolved = review.answers.filter((a) => a.state === "pending");
  const ignored = review.answers.filter((a) => a.state === "ignored");
  const count = unresolved.length + pending.length;
  const conflict = draft && draft.version !== review.version;
  const messageByID = new Map(messages.map((m) => [m.id, m]));
  const fragments = new Map(
    review.fragments.map((f) => [f.message_id, f.text]),
  );
  const answerByID = new Map(review.answers.map((a) => [a.message_id, a]));
  const [citation, setCitation] = useState<Citation>();
  const highlight = useRef<HTMLElement>(null);
  useImperativeHandle(locator, () => (target) => {
    if (target) {
      player.stop();
      const same = answerByID.get(target.mid)?.question_id === target.question;
      setView(same ? "逐题复盘" : "完整原文");
    } else if (citation) {
      player.stop(citation.mid);
    }
    setCitation(target);
  });
  useLayoutEffect(() => {
    if (!citation) return;
    highlight.current?.focus({ preventScroll: true });
    highlight.current?.scrollIntoView({ block: "center" });
  }, [citation]);
  function original(m: ReviewMessage) {
    if (citation?.mid !== m.id || m.role !== "user") return <p>{m.text}</p>;
    const at = m.text.indexOf(citation.quote);
    if (at === -1) return <p>{m.text}</p>;
    return (
      <>
        <small className="citation-source">
          第 {citation.version} 版依据 · 发言 {m.id}
          {answerByID.get(m.id)?.question_id !== citation.question &&
            " · 归属已变更，显示原发言"}
        </small>
        <p>
          {m.text.slice(0, at)}
          <mark ref={highlight} tabIndex={-1}>
            {citation.quote}
          </mark>
          {m.text.slice(at + citation.quote.length)}
        </p>
      </>
    );
  }
  function stage(edit: Edit, summary: string) {
    setSaved(false);
    setError("");
    setDraft({ edit, summary, version: review.version });
  }
  async function save() {
    if (!draft || conflict || saving) return;
    setSaving(true);
    setError("");
    const queryKey = ["session", id];
    try {
      const response = await fetch(
        `/sessions/${encodeURIComponent(id)}/review`,
        {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ ...draft.edit, version: draft.version }),
        },
      );
      if (!response.ok) {
        if (response.status === 409)
          await client.invalidateQueries({ queryKey });
        throw new Error(
          response.status === 400
            ? draft.edit.action === "restore"
              ? "无法恢复。请先取消与这段原文重叠的题目，再恢复原题。"
              : "无法应用，请检查选区是否与已有题目重叠或目标是否仍有效。"
            : response.status === 409
              ? "复盘已更新，请核对最新内容。"
              : "保存失败，请检查本机存储后重试。",
        );
      }
      await client.invalidateQueries({ queryKey });
      setDraft(undefined);
      setSaved(true);
    } catch (e) {
      setError(e instanceof Error ? e.message : "保存失败，请重试。");
    } finally {
      setSaving(false);
    }
  }
  function context(mid: number, partial = false) {
    const index = messages.findIndex((m) => m.id === mid);
    const prev = messages[index - 1];
    const next = messages[index + 1];
    const before = partial
      ? messages[index]?.text
      : prev && (fragments.get(prev.id) ?? prev.text);
    const after = partial ? next?.text : (fragments.get(mid) ?? next?.text);
    return (
      <div className="review-context">
        {before && <p>上文 · {before}</p>}
        {after && <p>下文 · {after}</p>}
      </div>
    );
  }
  function audioFor(m: ReviewMessage, a?: Answer) {
    if (m.role !== "user" || !a || a.source === "text") return null;
    if (a.source === "unknown")
      return <p className="note">旧记录未区分语音和文字，无法定位原声。</p>;
    return <AnswerAudio mid={m.id} recording={m.audio} player={player} />;
  }
  function answerRow(a: Answer) {
    const message = messageByID.get(a.message_id);
    if (!message) return null;
    const selected =
      draft?.edit.message_id === a.message_id ? draft.edit : undefined;
    return (
      <div key={message.id} className="review-answer" data-answer={message.id}>
        <small>
          {source[a.source]}
          {a.state === "pending"
            ? " · 待确认"
            : a.state === "ignored"
              ? " · 非回答"
              : ""}
        </small>
        {original(message)}
        {audioFor(message, a)}
        {a.state === "pending" && context(message.id)}
        <label>
          回答归属
          <select
            aria-label={`回答归属 ${message.id}`}
            value={
              selected?.action === "assign"
                ? selected.question_id
                : selected?.action === "unassign"
                  ? "pending"
                  : selected?.action === "ignore"
                    ? "ignored"
                    : (a.question_id ?? a.state)
            }
            onChange={(e) => {
              const value = e.currentTarget.value;
              const q = active.find((item) => item.id === value);
              const dest = q
                ? `第 ${active.indexOf(q) + 1} 题 · ${q.text}`
                : value === "ignored"
                  ? "非回答"
                  : "待确认";
              stage(
                {
                  message_id: message.id,
                  action: q
                    ? "assign"
                    : value === "ignored"
                      ? "ignore"
                      : "unassign",
                  question_id: q?.id,
                },
                `「${message.text}」 → ${dest}`,
              );
            }}
          >
            <option value="pending">待确认</option>
            {active.map((q, i) => (
              <option key={q.id} value={q.id}>
                第 {i + 1} 题 · {q.text}
              </option>
            ))}
            <option value="ignored">非回答</option>
          </select>
        </label>
      </div>
    );
  }
  function originalLink(q: Question) {
    const select = q.state === "pending";
    function showOriginal() {
      player.stop();
      setCitation(undefined);
      setView("完整原文");
      requestAnimationFrame(() => {
        const row = document.getElementById(`original-${q.message_id}`);
        const field = row?.querySelector("textarea");
        const details = field?.closest("details");
        const text = q.fragment
          ? fragments.get(q.message_id)
          : messageByID.get(q.message_id)?.text;
        if (select && field && details && text) {
          // Use the recorded span, since the same words may occur twice.
          const prefix = [...text].slice(0, q.start).join("");
          const start = textareaValue(prefix).length;
          details.open = true;
          field.focus({ preventScroll: true });
          field.setSelectionRange(start, start + textareaValue(q.text).length);
          field.scrollIntoView({ block: "center" });
          return;
        }
        row?.scrollIntoView({ block: "center" });
      });
    }
    return (
      <button type="button" onClick={showOriginal}>
        {select ? "从原文选题" : "查看原文"}
      </button>
    );
  }
  function dismiss(q: Question) {
    const n = review.answers.filter((a) => a.question_id === q.id).length;
    return (
      <button
        type="button"
        onClick={() =>
          stage(
            { action: "dismiss", question_id: q.id },
            `取消「${q.text}」${n ? `，${n} 段回答将回到待确认` : ""}`,
          )
        }
      >
        {q.state === "pending" ? "忽略片段" : "取消此题"}
      </button>
    );
  }
  return (
    <section className="review" aria-label="会话复盘" data-testid="review">
      <div className="section-heading">
        <h3>会话复盘</h3>
        <small>
          {active.length} 题 · {review.answers.length} 段发言
        </small>
      </div>
      {draft || saving ? (
        <p className="note">请先保存或取消复盘修改，再导出本场或重跑评分。</p>
      ) : (
        <div className="review-actions">
          {rescore}
          <SessionExport
            key={recordingDeleted ? "text" : "original"}
            id={id}
            stop={player.stop}
          />
        </div>
      )}
      <div className="review-tabs">
        {views.map((v) => (
          <button
            key={v}
            type="button"
            aria-pressed={view === v}
            onClick={() => {
              if (v !== view) player.stop();
              setCitation(undefined);
              setView(v);
            }}
          >
            {v}
            {v === "待确认" && count > 0 ? ` (${count})` : ""}
          </button>
        ))}
      </div>
      {saved && (
        <p aria-live="polite" className="note">
          归属已保存，原文和评分保持不变。
        </p>
      )}
      <fieldset disabled={saving} className="review-body">
        {view === "逐题复盘" && (
          <>
            {!active.length && (
              <p className="note">
                暂无已确认的面试题。可在待确认或完整原文中整理。
              </p>
            )}
            {active.map((q, i) => {
              const answers = review.answers.filter(
                (a) => a.question_id === q.id,
              );
              return (
                <article
                  key={q.id}
                  className="review-card"
                  data-question={q.id}
                >
                  <small>
                    第 {i + 1} 题 · {q.kind === "followup" ? "追问" : "面试题"}
                  </small>
                  <h4>{q.text}</h4>
                  {answers.length ? (
                    answers.map(answerRow)
                  ) : (
                    <p className="note">暂无已归属的回答</p>
                  )}
                  <div className="review-actions">
                    {dismiss(q)}
                    {originalLink(q)}
                  </div>
                </article>
              );
            })}
          </>
        )}
        {view === "待确认" && (
          <>
            {count === 0 && <p className="note">没有待确认的题面或回答。</p>}
            {pending.map((q) => (
              <article key={q.id} className="review-card">
                <small>{q.fragment ? "中断片段" : "题面"} · 待确认</small>
                <h4>{q.text}</h4>
                {context(q.message_id, !!q.fragment)}
                <div className="review-actions">
                  {(["question", "followup"] as const).map((kind) => (
                    <button
                      key={kind}
                      type="button"
                      onClick={() =>
                        stage(
                          { action: "confirm", question_id: q.id, kind },
                          `确认为${kind === "question" ? "面试题" : "追问"} · ${q.text}`,
                        )
                      }
                    >
                      {kind === "question" ? "确认为面试题" : "确认为追问"}
                    </button>
                  ))}
                  {originalLink(q)}
                  {dismiss(q)}
                </div>
              </article>
            ))}
            {unresolved.map(answerRow)}
            {ignored.length > 0 && (
              <details
                onToggle={(e) => {
                  if (
                    !e.currentTarget.open &&
                    ignored.some((a) => a.message_id === player.selection?.mid)
                  )
                    player.stop();
                }}
              >
                <summary>非回答（{ignored.length}）</summary>
                {ignored.map(answerRow)}
              </details>
            )}
            {removed.length > 0 && (
              <details>
                <summary>已取消（{removed.length}）</summary>
                {removed.map((q) => (
                  <div key={q.id} className="review-card">
                    <p>{q.text}</p>
                    <button
                      type="button"
                      onClick={() =>
                        stage(
                          { action: "restore", question_id: q.id },
                          `恢复「${q.text}」，不自动转移回答`,
                        )
                      }
                    >
                      恢复
                    </button>
                  </div>
                ))}
              </details>
            )}
          </>
        )}
        {view === "完整原文" && (
          <ul className="history-messages">
            {messages.map((m) => {
              const a = answerByID.get(m.id);
              const fragment = fragments.get(m.id);
              const index = active.findIndex((q) => q.id === a?.question_id);
              return (
                <li id={`original-${m.id}`} key={m.id}>
                  <small>
                    {m.role === "user"
                      ? `我 · ${a ? source[a.source] : "来源未知"}`
                      : "面试官"}
                    {a &&
                      (index >= 0
                        ? ` · 第 ${index + 1} 题`
                        : a.state === "ignored"
                          ? " · 非回答"
                          : " · 待确认")}
                  </small>
                  {original(m)}
                  {audioFor(m, a)}
                  {m.role === "assistant" && (
                    <Extract message={m} fragment={false} stage={stage} />
                  )}
                  {fragment && (
                    <div className="review-context">
                      <small>面试官 · 中断片段（仅供核对）</small>
                      <p>{fragment}</p>
                      <Extract
                        message={{ ...m, text: fragment }}
                        fragment
                        stage={stage}
                      />
                    </div>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </fieldset>
      {draft && (
        <div className="review-save">
          <p>{draft.summary}</p>
          {conflict && (
            <p role="alert">
              另一页面已更新复盘，已保留你的选择。请核对最新内容再保存。
            </p>
          )}
          {error && !conflict && <p role="alert">{error}</p>}
          <div className="review-actions">
            {conflict ? (
              <button
                type="button"
                onClick={() => stage(draft.edit, draft.summary)}
              >
                已核对最新内容
              </button>
            ) : (
              <button
                type="button"
                disabled={saving}
                className="primary"
                onClick={() => void save()}
              >
                {saving ? "保存中…" : "保存复盘"}
              </button>
            )}
            <button
              type="button"
              disabled={saving}
              onClick={() => {
                setDraft(undefined);
                setError("");
              }}
            >
              取消修改
            </button>
          </div>
        </div>
      )}
    </section>
  );
}
