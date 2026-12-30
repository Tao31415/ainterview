import { useEffect, useState } from "react";
import {
  type Citation,
  type Feedback,
  QuestionFeedback,
} from "./QuestionFeedback";
import {
  type RetakeControls,
  RetakeDialog,
  type RetakeQuestion,
  retakeIssue,
} from "./Retake";
import type { ReviewMessage } from "./ReviewPanel";

export type ScoreReport = {
  session_id: string;
  version: number;
  overall: number;
  created_at: number;
  model: string | null;
  dimensions: {
    name: string;
    score: number;
    weight: number | null;
    criteria: string | null;
  }[];
  answer_message_ids: number[] | null;
  feedback: Feedback | null;
};

export function ReportBody({
  report,
  retake,
  messages,
  previous,
  reviewVersion,
  locate,
}: {
  report: ScoreReport;
  retake?: RetakeControls;
  messages?: ReviewMessage[];
  reviewVersion?: number;
  locate?: (target?: Citation) => void;
  previous?: boolean;
}) {
  const [question, setQuestion] = useState<RetakeQuestion>();
  const issue = retake && retakeIssue(report);
  const ids = report.answer_message_ids;
  const answers = new Map(
    messages?.filter((m) => m.role === "user").map((m) => [m.id, m]),
  );
  return (
    <div className="report-body" data-version={report.version}>
      <p className="score-overall" data-testid="score-overall">
        {messages ? (
          <>
            {previous && "上次有效"}总分：{report.overall.toFixed(1)}
          </>
        ) : (
          <>总分 {report.overall}</>
        )}
      </p>
      <p className="note">
        评分时间 {new Date(report.created_at).toLocaleString()}
        <br />
        评分模型 {report.model ?? "未知"}
      </p>
      {report.dimensions.length > 0 ? (
        <ul className="score-dimensions">
          {report.dimensions.map((d) => (
            <li key={d.name}>
              <div className="score-row">
                <strong>{d.name}</strong>
                <strong>{messages ? d.score.toFixed(1) : d.score}</strong>
              </div>
              <div className="note report-criterion">
                权重 {d.weight ?? "未知"} · 标准 {d.criteria ?? "未知"}
              </div>
            </li>
          ))}
        </ul>
      ) : (
        <p className="note">未记录维度分</p>
      )}
      {ids === null ? (
        <p className="note">送评发言未知，引用原句未知。</p>
      ) : (
        <>
          {messages && ids.length ? (
            <details>
              <summary>查看送评发言（{ids.length} 段）</summary>
              {ids.map((id) => (
                <p key={id}>
                  <small>发言 {id}</small>
                  <br />
                  {answers.get(id)?.text ?? "原文不可用"}
                </p>
              ))}
            </details>
          ) : (
            <p className="note">
              {ids.length
                ? `包内送评发言编号为 ${ids.join("、")}`
                : "没有可列出的送评发言。"}
            </p>
          )}
          {!report.feedback && (
            <p className="note">本版未收录逐题评价，引用原句未知。</p>
          )}
        </>
      )}
      {issue && <p className="note">{issue}</p>}
      {retake && question && (
        <RetakeDialog
          report={report}
          controls={retake}
          question={question}
          cancel={() => setQuestion(undefined)}
        />
      )}
      {report.feedback && (
        <QuestionFeedback
          version={report.version}
          feedback={report.feedback}
          reviewVersion={reviewVersion}
          locate={locate}
          answers={answers}
          onRetake={
            retake && !issue
              ? (q) => {
                  retake.stop?.();
                  setQuestion(q);
                }
              : undefined
          }
        />
      )}
    </div>
  );
}

// The parent keys this view by session. Follow new results unless the reader
// explicitly chose an earlier report. Never use the current job as a report.
export function ScoreReports({
  retake,
  reports,
  messages,
  previous,
  reviewVersion,
  locate,
}: {
  reports: ScoreReport[];
  retake: RetakeControls;
  messages: ReviewMessage[];
  previous: boolean;
  reviewVersion?: number;
  locate?: (target?: Citation) => void;
}) {
  const [selected, setSelected] = useState<number>();
  const latest = reports[0];
  const report = reports.find((r) => r.version === selected) ?? latest;
  const version = report?.version;
  useEffect(() => {
    if (version !== undefined) locate?.();
  }, [version, locate]);
  if (!report) return null;
  return (
    <div className="score-reports" data-testid="score-reports">
      <div className="report-heading">
        <strong>评分报告</strong>
        {reports.length > 1 ? (
          <select
            aria-label="评分报告版本"
            value={report.version}
            onChange={(event) => {
              const value = Number(event.target.value);
              setSelected(value === latest.version ? undefined : value);
            }}
          >
            {reports.map((r) => (
              <option key={r.version} value={r.version}>
                第 {r.version} 版{r === latest ? " · 最新成功" : ""}
              </option>
            ))}
          </select>
        ) : (
          <span>第 {report.version} 版 · 最新成功</span>
        )}
      </div>
      {report !== latest && (
        <p className="note">
          正在查看历史版本，最新成功报告为第 {latest.version} 版。
        </p>
      )}
      <ReportBody
        key={report.version}
        report={report}
        retake={retake}
        messages={messages}
        locate={locate}
        reviewVersion={reviewVersion}
        previous={previous && report === latest}
      />
    </div>
  );
}
