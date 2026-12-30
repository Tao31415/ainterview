import { type QueryClient, useQuery } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState } from "react";
import { AnswerAudio, type Recording, useAnswerPlayback } from "./AnswerAudio";
import type { Dimension } from "./QuestionFeedback";

type Side = {
  session_id: string;
  version: number;
  versions: number[];
  text: string;
  model: string;
  answers: { id: number; text: string; audio?: Recording }[];
};
type Grade = {
  weight: number | null;
  criteria: string;
  feedback?: Dimension;
};
type Comparison = {
  source: Side;
  retake: Side;
  origin_version: number;
  issues: string[];
  dimensions: {
    name: string;
    source: Grade | null;
    retake: Grade | null;
    issues: string[];
    delta?: number;
  }[];
};
const sides = ["source", "retake"] as const;
type SideKey = (typeof sides)[number];
const labels = { source: "原场", retake: "重练" };
type Target = { side: SideKey; mid: number; quote: string };

// Scope invalidation to the open pair. Removing audio must leave the other
// side mounted, even while its answer is playing.
export function invalidateComparisons(
  client: QueryClient,
  id?: string,
  scope?: "audio" | "session",
) {
  const filter = {
    queryKey: ["comparison"],
    predicate: ({ queryKey }: { queryKey: readonly unknown[] }) =>
      !id || queryKey.slice(1).includes(id),
  };
  if (scope === "session") {
    client.removeQueries(filter);
    return;
  }
  void client.cancelQueries(filter);
  if (scope === "audio") {
    client.setQueriesData<Comparison>(filter, (data) => {
      if (!data) return data;
      const key = data.source.session_id === id ? "source" : "retake";
      const side = data[key];
      return {
        ...data,
        [key]: {
          ...side,
          answers: side.answers.map((a) =>
            a.audio ? { ...a, audio: { status: "deleted" } } : a,
          ),
        },
      };
    });
  }
  void client.invalidateQueries(filter);
}

type Props = {
  id: string;
  source: string;
  busy: boolean;
  connected: boolean;
  stop: () => void;
};

export function CompareAnswers({ id, source, busy, connected, stop }: Props) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button
        type="button"
        className="export-open"
        disabled={!connected}
        onClick={() => {
          stop();
          setOpen(true);
        }}
      >
        对照两次回答
      </button>
      {open && (
        <ComparisonDialog
          id={id}
          source={source}
          busy={busy}
          connected={connected}
          close={() => setOpen(false)}
        />
      )}
    </>
  );
}

function ComparisonDialog({
  id,
  source,
  busy,
  connected,
  close,
}: Omit<Props, "stop"> & { close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const pending = useRef<AbortController>();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const path = `/sessions/${encodeURIComponent(id)}/comparison/${encodeURIComponent(source)}`;
  const query = useQuery({
    queryKey: ["comparison", id, source],
    queryFn: async ({ signal }): Promise<Comparison> => {
      const response = await fetch(path, { signal, cache: "no-store" });
      if (!response.ok)
        throw new Error("无法读取对照，请核对两场是否仍有报告。");
      return response.json();
    },
    enabled: connected,
    gcTime: 0,
    retry: false,
  });
  useLayoutEffect(() => {
    const node = dialog.current;
    node?.showModal();
    return () => {
      pending.current?.abort();
      node?.close();
    };
  }, []);
  async function select(side: SideKey, version: number) {
    const data = query.data;
    if (!data || pending.current) return;
    const request = new AbortController();
    pending.current = request;
    setSaving(true);
    setError("");
    try {
      const response = await fetch(path, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        signal: request.signal,
        body: JSON.stringify({
          source_version: side === "source" ? version : data.source.version,
          retake_version: side === "retake" ? version : data.retake.version,
        }),
      });
      if (!response.ok) throw new Error();
    } catch {
      if (!request.signal.aborted)
        setError("未能确认切换结果，请核对下方的报告版本。");
    } finally {
      // Fetch the committed choice even after a lost response. Never install
      // a late PUT response over newer audio or deletion notifications.
      if (!request.signal.aborted) {
        await query.refetch();
        pending.current = undefined;
        setSaving(false);
      }
    }
  }
  return (
    <dialog
      ref={dialog}
      className="export-dialog comparison"
      aria-labelledby="compare-title"
      onCancel={close}
    >
      <header>
        <h3 id="compare-title">对照两次回答</h3>
        <button type="button" onClick={close}>
          关闭对照
        </button>
      </header>
      <div className="export-body" aria-busy={saving || query.isFetching}>
        {!connected ? (
          <p>正在重连，连接后重新核对两场资料。</p>
        ) : query.isError ? (
          <p className="error" role="alert">
            {query.error instanceof TypeError
              ? "读取失败，请检查 Core 连接。"
              : query.error.message}{" "}
            <button type="button" onClick={() => void query.refetch()}>
              重新加载
            </button>
          </p>
        ) : !query.data ? (
          <p>正在核对两版报告…</p>
        ) : (
          <>
            {error && (
              <p role="alert" className="error">
                {error}
              </p>
            )}
            <ComparisonBody
              key={`${query.data.source.version}-${query.data.retake.version}`}
              data={query.data}
              saving={saving}
              busy={busy}
              select={select}
            />
          </>
        )}
      </div>
    </dialog>
  );
}

function ComparisonBody({
  data,
  busy,
  saving,
  select,
}: {
  data: Comparison;
  busy: boolean;
  saving: boolean;
  select: (side: SideKey, v: number) => void;
}) {
  const player = useAnswerPlayback(data.retake.session_id, busy || saving);
  const [target, setTarget] = useState<Target>();
  const mark = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    if (!target) return;
    mark.current?.focus({ preventScroll: true });
    mark.current?.scrollIntoView({ block: "center" });
  }, [target]);
  function locate(t: Target) {
    player.stop();
    setTarget(t);
  }
  return (
    <>
      <p className="comparison-title">{data.source.text || data.retake.text}</p>
      <p className="note" aria-live="polite">
        {saving
          ? "正在切换版本…"
          : `从原场第 ${data.origin_version} 版发起重练。切换会保存对照版本，重跑评分不会自动切换。`}
      </p>
      <div className="compare-grid">
        {sides.map((key) => {
          const side = data[key];
          return (
            <section
              key={key}
              className="compare-side"
              data-testid={`answers-${key}`}
            >
              <div className="report-heading">
                <strong>{labels[key]}回答</strong>
                <select
                  aria-label={`${labels[key]}报告版本`}
                  value={side.version}
                  disabled={saving || side.versions.length < 2}
                  onChange={(event) => select(key, Number(event.target.value))}
                >
                  {side.versions.map((v) => (
                    <option key={v} value={v}>
                      第 {v} 版
                      {key === "source" && v === data.origin_version
                        ? " · 来源"
                        : ""}
                    </option>
                  ))}
                </select>
              </div>
              <p className="note">
                会话 {side.session_id}
                <br />
                评分模型 {side.model.trim() || "未知"}
              </p>
              {key === "retake" && data.source.text !== side.text && (
                <p>{side.text}</p>
              )}
              {!side.answers.length && <p>本版没有可核实的本题回答。</p>}
              {side.answers.map((a) => {
                const quote =
                  target?.side === key && target.mid === a.id
                    ? target.quote
                    : "";
                const at = quote ? a.text.indexOf(quote) : -1;
                return (
                  <div key={a.id} className="compare-answer">
                    <small>发言 {a.id}</small>
                    <p>
                      {at < 0 ? (
                        a.text
                      ) : (
                        <>
                          {a.text.slice(0, at)}
                          <mark tabIndex={-1} ref={mark}>
                            {quote}
                          </mark>
                          {a.text.slice(at + quote.length)}
                        </>
                      )}
                    </p>
                    {a.audio && (
                      <AnswerAudio
                        session={side.session_id}
                        mid={a.id}
                        recording={a.audio}
                        player={player}
                      />
                    )}
                  </div>
                );
              })}
            </section>
          );
        })}
      </div>
      <h4>逐项对照</h4>
      {data.issues.length > 0 ? (
        <p className="comparison-warning">
          仅并列展示，无法计算分差。{data.issues.join("；")}。
        </p>
      ) : (
        <p className="note">分差使用本题同一维度的重练分减去原场分。</p>
      )}
      {data.dimensions.map((d) => (
        <section className="compare-dimension" key={d.name}>
          <div className="report-heading">
            <strong>{d.name}</strong>
            {d.delta !== undefined && (
              <strong className="compare-delta" data-testid="comparison-delta">
                分差 {d.delta > 0 ? "+" : ""}
                {Number(d.delta.toPrecision(12))}
              </strong>
            )}
          </div>
          {d.issues.length > 0 && (
            <p className="comparison-warning">
              本项不可比。{d.issues.join("；")}。
            </p>
          )}
          <div className="compare-grid">
            {sides.map((key) => (
              <GradeCard key={key} side={key} grade={d[key]} locate={locate} />
            ))}
          </div>
        </section>
      ))}
    </>
  );
}

function GradeCard({
  side,
  grade,
  locate,
}: { side: SideKey; grade: Grade | null; locate: (t: Target) => void }) {
  const d = grade?.feedback;
  return (
    <div className="compare-grade" data-testid={`grade-${side}`}>
      <strong>
        {labels[side]} ·{" "}
        {d?.status === "scored" ? `${d.score} 分` : "无可核实分数"}
      </strong>
      {grade && (
        <p className="note">
          权重 {grade.weight ?? "未知"} · 标准 {grade.criteria.trim() || "未知"}
        </p>
      )}
      {d?.status === "scored" && (
        <button
          type="button"
          className="evidence-link"
          onClick={() => locate({ side, mid: d.message_id, quote: d.quote })}
        >
          「{d.quote}」<small>定位发言 {d.message_id} ↑</small>
        </button>
      )}
      {d && <p>理由　{d.reason}</p>}
      {d?.status === "scored" && <p>下次尝试　{d.suggestion}</p>}
    </div>
  );
}
