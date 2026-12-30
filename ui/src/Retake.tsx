import { useLayoutEffect, useRef } from "react";
import type { Feedback } from "./QuestionFeedback";
import type { ScoreReport } from "./ScoreReports";
import type { RetakeSource } from "./transport";

export type RetakeQuestion = Feedback["questions"][number];

export type RetakeControls = {
  busy: boolean;
  textReady: boolean;
  voiceReady: boolean;
  onStarted?: () => void;
  start: (source: RetakeSource, voice: boolean, onStarted?: () => void) => void;
  stop?: () => void;
};

export function retakeIssue(report: ScoreReport) {
  const dimensions = report.dimensions;
  if (!report.feedback?.questions.length)
    return "本版没有可核实的题面，无法重练。";
  if (
    !dimensions.length ||
    dimensions.some(
      (d) =>
        !d.name.trim() ||
        d.weight == null ||
        d.weight < 0 ||
        !d.criteria?.trim(),
    )
  )
    return "本版评分维度、权重或标准不完整，无法按原条件重练。";
}

export function RetakeDialog({
  report,
  question,
  controls,
  cancel,
}: {
  report: ScoreReport;
  question: RetakeQuestion;
  controls: RetakeControls;
  cancel: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const submitting = useRef(false);
  useLayoutEffect(() => {
    const node = dialog.current;
    node?.showModal();
    return () => node?.close();
  }, []);
  function start(voice: boolean) {
    if (
      submitting.current ||
      controls.busy ||
      !controls.textReady ||
      (voice && !controls.voiceReady)
    )
      return;
    submitting.current = true;
    controls.start(
      {
        session_id: report.session_id,
        report_version: report.version,
        question_id: question.question_id,
      },
      voice,
      controls.onStarted,
    );
    cancel();
  }
  return (
    <dialog
      className="export-dialog retake-dialog"
      ref={dialog}
      aria-labelledby="retake-heading"
      onCancel={cancel}
    >
      <header>
        <h3 id="retake-heading">同题重练</h3>
        <button type="button" onClick={cancel}>
          取消重练
        </button>
      </header>
      <div className="export-body">
        <p className="note">
          来源会话 {report.session_id} · 第 {report.version} 版
        </p>
        <div className="retake-question">
          <small>{question.kind === "followup" ? "追问" : "面试题"}</small>
          <p>{question.text}</p>
        </div>
        <h4>沿用本版评分维度</h4>
        {report.dimensions.map((d) => (
          <div key={d.name} className="rescore-criterion">
            <strong>
              {d.name} · 权重 {d.weight}
            </strong>
            <p>{d.criteria}</p>
          </div>
        ))}
        <p className="note">
          新会话只问这一题，可分段回答。结束后用当前评分模型单独评分，原回答和报告保持不变。
        </p>
        {controls.busy ? (
          <p className="export-notice">请等待当前会话结束并完成收尾。</p>
        ) : !controls.textReady ? (
          <p className="export-notice">请先完成对话生成检查，再开始重练。</p>
        ) : (
          <p className="note">
            {controls.voiceReady
              ? "语音重练会开启麦克风并播报原题。"
              : "语音检查尚未全部通过，可先用文字作答。"}
            模型服务可能产生费用。
          </p>
        )}
      </div>
      <footer>
        <button
          type="button"
          className={controls.voiceReady ? "" : "primary"}
          disabled={controls.busy || !controls.textReady}
          onClick={() => start(false)}
        >
          文字重练
        </button>
        {controls.voiceReady && (
          <button
            type="button"
            className="primary"
            disabled={controls.busy || !controls.textReady}
            onClick={() => start(true)}
          >
            语音重练
          </button>
        )}
      </footer>
    </dialog>
  );
}

export function RetakeOrigin({
  source,
  question,
}: { source: RetakeSource; question?: string }) {
  return (
    <p data-testid="retake-origin" className="note retake-origin">
      来源会话 {source.session_id} · 第 {source.report_version} 版
      {question && (
        <>
          <br />
          <strong title={source.question_id}>{question}</strong>
        </>
      )}
    </p>
  );
}
