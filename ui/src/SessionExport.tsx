import { useLayoutEffect, useRef, useState } from "react";

import { ReportBody, type ScoreReport } from "./ScoreReports";

type Answer = {
  message_id: number;
  text: string;
  source: string;
  note?: string;
  file?: string;
  range?: { start_sample: number; end_sample: number; sample_rate: number };
};
type Manifest = {
  session_id: string;
  started_at: number;
  ended_at: number;
  question_count: number;
  answer_count: number;
  clip_count: number;
  groups: { label: string; text: string; answers: Answer[] }[];
  unmarked?: string[];
  notices: string[];
  reports: ScoreReport[];
};

function Preview({ data }: { data: Manifest }) {
  return (
    <>
      <p className="note">
        会话 {data.session_id}
        <br />
        {new Date(data.started_at).toLocaleString()} 至{" "}
        {new Date(data.ended_at).toLocaleString()}
      </p>
      <p className="export-counts">
        {data.question_count} 题 · {data.answer_count} 段发言 ·{" "}
        {data.clip_count} 段原声
      </p>
      {data.reports.length > 0 && (
        <>
          <h4>全部评分报告 · 共 {data.reports.length} 版</h4>
          <p className="note">
            包含各版评分模型名称、权重、评分标准和可导出的逐题评价，请核对后再分享。
          </p>
          {data.reports.map((report, i) => (
            <section key={report.version} className="score-reports">
              <strong>
                第 {report.version} 版{i === 0 && " · 最新成功"}
              </strong>
              <ReportBody report={report} />
            </section>
          ))}
        </>
      )}
      {data.notices.map((text) => (
        <p key={text} className="export-notice">
          {text}
        </p>
      ))}
      {data.unmarked && (
        <section className="export-group">
          <small>面试官原文 · 未标注题面</small>
          {data.unmarked.map((text, i) => (
            <article key={`${i}-${text}`}>
              <p>{text}</p>
            </article>
          ))}
        </section>
      )}
      {data.groups.map((group, i) => (
        <section className="export-group" key={`${group.label}-${i}`}>
          <small>{group.label}</small>
          {group.text && <h4>{group.text}</h4>}
          {group.answers.length === 0 && (
            <p className="note">暂无已归属的回答。</p>
          )}
          {group.answers.map(
            ({ message_id, source, text, note, file, range }) => (
              <article key={message_id}>
                <small>
                  {source} · 发言 {message_id}
                </small>
                <p>{text}</p>
                {note && <p className="export-notice">{note}</p>}
                {range && (
                  <p className="export-range">
                    {file} ·{" "}
                    {(
                      (range.end_sample - range.start_sample) /
                      range.sample_rate
                    ).toFixed(2)}{" "}
                    秒 · {range.sample_rate} Hz
                    <br />
                    采样点 [{range.start_sample}, {range.end_sample})
                  </p>
                )}
              </article>
            ),
          )}
        </section>
      ))}
    </>
  );
}

type Stage =
  | { state: "checking" }
  | { state: "error"; reason: string }
  | { state: "preview" | "downloading"; data: Manifest; tag: string };

export function SessionExport({ id, stop }: { id: string; stop: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const request = useRef<AbortController>();
  const [stage, setStage] = useState<Stage>({ state: "checking" });
  const [downloaded, setDownloaded] = useState(false);
  const path = `/sessions/${encodeURIComponent(id)}/export`;
  // ReviewPanel is keyed by the selected session. A late result must never
  // open a download after closing the dialog or leaving this session.
  useLayoutEffect(() => () => request.current?.abort(), []);

  function close() {
    request.current?.abort();
    setStage({ state: "checking" });
    dialog.current?.close();
  }

  async function run(confirm?: Extract<Stage, { tag: string }>) {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    const { signal } = controller;
    setDownloaded(false);
    stop();
    setStage(
      confirm ? { ...confirm, state: "downloading" } : { state: "checking" },
    );
    if (!dialog.current?.open) dialog.current?.showModal();
    if (!confirm) dialog.current?.querySelector(".export-body")?.scrollTo(0, 0);
    try {
      const response = await fetch(path, {
        method: confirm ? "POST" : "GET",
        headers: confirm ? { "If-Match": confirm.tag } : undefined,
        signal,
        cache: "no-store",
      });
      if (signal.aborted) return;
      if (!response.ok) {
        setStage({
          state: "error",
          reason:
            response.status === 412
              ? "复盘、评分或录音已变化。请重新核对本场资料。"
              : response.status === 404
                ? "找不到这场已结束的会话，请刷新历史。"
                : "暂时无法导出，请检查本机存储和 Core 连接后重试。",
        });
        return;
      }
      if (!confirm) {
        const tag = response.headers.get("ETag");
        const data: Manifest = await response.json();
        if (signal.aborted) return;
        if (!tag || data.session_id !== id)
          throw new Error("Unexpected preview");
        setStage({ state: "preview", data, tag });
        return;
      }
      const blob = await response.blob();
      if (signal.aborted) return;
      if (!blob.size || blob.type !== "application/zip")
        throw new Error("Unexpected archive");
      const link = document.createElement("a");
      link.href = URL.createObjectURL(blob);
      link.download = `ainterview-${id}.zip`;
      window.setTimeout(() => URL.revokeObjectURL(link.href), 30000);
      link.click();
      close();
      setDownloaded(true);
    } catch {
      if (!signal.aborted) {
        setStage({
          state: "error",
          reason: "导出失败，请检查连接和可用空间后重试。",
        });
      }
    }
  }

  return (
    <>
      <button type="button" className="export-open" onClick={() => void run()}>
        导出本场
      </button>
      {downloaded && (
        <p aria-live="polite" className="note">
          已请求下载。请解压整个 ZIP，再打开 index.html。
        </p>
      )}
      <dialog
        className="export-dialog"
        aria-labelledby="export-heading"
        ref={dialog}
        onCancel={close}
      >
        <header>
          <h3 id="export-heading">核对导出内容</h3>
          <button type="button" onClick={close}>
            取消导出
          </button>
        </header>
        <div className="export-body">
          {stage.state === "checking" && (
            <p aria-live="polite">正在核对本场资料和原声…</p>
          )}
          {stage.state === "error" && (
            <p className="error" role="alert">
              {stage.reason}
            </p>
          )}
          {"data" in stage && <Preview data={stage.data} />}
        </div>
        <footer>
          {stage.state === "error" ? (
            <button type="button" onClick={() => void run()}>
              重新核对
            </button>
          ) : (
            "data" in stage && (
              <>
                <p className="note">
                  仅打包清单中的资料。ZIP 未加密，请妥善保管。解压后打开
                  index.html 即可离线查看。
                </p>
                <button
                  type="button"
                  className="primary"
                  disabled={stage.state === "downloading"}
                  onClick={() => void run(stage)}
                >
                  {stage.state === "downloading" ? "正在打包…" : "确认下载 ZIP"}
                </button>
              </>
            )
          )}
        </footer>
      </dialog>
    </>
  );
}
