import type { RetakeQuestion } from "./Retake";
import type { ReviewMessage } from "./ReviewPanel";

export type Dimension = {
  name: string;
  reason: string;
} & (
  | {
      status: "scored";
      score: number;
      message_id: number;
      quote: string;
      suggestion: string;
    }
  | { status: "insufficient_evidence" | "not_applicable" }
);

const unavailable = {
  pending_question: "题面待确认，暂不评分。",
  pending_answer: "回答归属待确认，暂不评分。",
  unanswered: "未回答，不计分。",
  no_rubric: "未设置评分维度，仅评总分。",
};

export type Feedback = {
  review_version: number;
  pending_count: number;
  questions: {
    question_id: string;
    kind: "question" | "followup" | "candidate";
    text: string;
    state: "answered" | keyof typeof unavailable;
    answer_message_ids: number[];
    dimensions: Dimension[];
  }[];
};

export type Citation = {
  version: number;
  question: string;
  mid: number;
  quote: string;
};

export function QuestionFeedback({
  version,
  feedback,
  reviewVersion,
  locate,
  answers,
  onRetake,
}: {
  onRetake?: (q: RetakeQuestion) => void;
  version: number;
  feedback: Feedback;
  reviewVersion?: number;
  locate?: (target?: Citation) => void;
  answers: Map<number, ReviewMessage>;
}) {
  const numbers = new Map(
    feedback.questions
      .filter((q) => q.state !== "pending_question")
      .map((q, i) => [q.question_id, i + 1]),
  );
  return (
    <section className="question-feedback" aria-label="逐题评价">
      <h4>逐题评价</h4>
      {reviewVersion !== undefined &&
        reviewVersion !== feedback.review_version && (
          <p className="note">
            复盘已更新。本版保留评分时的归属，点击原句可核对原发言。
          </p>
        )}
      {feedback.pending_count > 0 && (
        <p className="note">
          评分时有 {feedback.pending_count} 段发言归属待确认，仅用于整场评分。
        </p>
      )}
      {!feedback.questions.length && (
        <p className="note">评分时没有可核对的题面。</p>
      )}
      {feedback.questions.map((q) => (
        <article key={q.question_id} data-evaluation={q.question_id}>
          <small>
            {numbers.has(q.question_id) &&
              `第 ${numbers.get(q.question_id)} 题 · `}
            {q.kind === "followup"
              ? "追问"
              : q.kind === "candidate"
                ? "待确认题面"
                : "面试题"}
          </small>
          <p>
            <strong>{q.text}</strong>
          </p>
          {q.state !== "answered" && (
            <p className="note">{unavailable[q.state]}</p>
          )}
          {onRetake &&
            (q.state === "pending_question" ||
            q.kind === "candidate" ||
            !q.text.trim() ? (
              <p className="note">
                题面尚未核实，请先确认题面并重跑评分后再重练。
              </p>
            ) : (
              <button
                type="button"
                className="export-open"
                onClick={() => onRetake(q)}
              >
                重练此题
              </button>
            ))}
          {q.dimensions.map((d) => {
            const message =
              d.status === "scored" ? answers.get(d.message_id) : undefined;
            return (
              <div key={d.name} className="dimension-feedback">
                <div className="score-row">
                  <strong>{d.name}</strong>
                  <strong>
                    {d.status === "scored"
                      ? `${d.score} 分`
                      : d.status === "insufficient_evidence"
                        ? "证据不足"
                        : "不适用"}
                  </strong>
                </div>
                {d.status === "scored" &&
                  (!locate ? (
                    <p>
                      「{d.quote}」 · 发言 {d.message_id}
                    </p>
                  ) : message?.text.includes(d.quote) &&
                    q.answer_message_ids.includes(d.message_id) ? (
                    <button
                      type="button"
                      className="evidence-link"
                      onClick={() =>
                        locate({
                          version,
                          question: q.question_id,
                          mid: d.message_id,
                          quote: d.quote,
                        })
                      }
                    >
                      <span>「{d.quote}」</span>
                      <small>
                        定位发言 {d.message_id}
                        {message.audio?.status === "ready" && " · 可回听"} →
                      </small>
                    </button>
                  ) : (
                    <p className="note">原句无法定位，发言原文不可用。</p>
                  ))}
                <p>
                  <span>理由</span>
                  {d.reason}
                </p>
                {d.status === "scored" && (
                  <p>
                    <span>下次尝试</span>
                    {d.suggestion}
                  </p>
                )}
              </div>
            );
          })}
        </article>
      ))}
    </section>
  );
}
