import { useRef, useState } from "react";
import type { Review } from "./ReviewPanel";

export type Cleanup = {
  session_id: string;
  scope: "audio" | "session";
};

export async function deleteMaterials(item: Cleanup) {
  const response = await fetch(
    `/sessions/${encodeURIComponent(item.session_id)}/deletion`,
    {
      method: "DELETE",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(item),
      cache: "no-store",
    },
  );
  if (response.status === 404) return "gone";
  if (response.status === 409)
    throw new Error("请确认本场已结束，并先完成原范围的清理。");
  if (!response.ok) throw new Error("无法删除，请检查本机存储后重试。");
  return response.status === 202 ? "pending" : "done";
}

export function SessionDeletion({
  id,
  endedAt,
  review,
  scoring,
  recordingDeleted,
  deleting,
  submit,
}: {
  id: string;
  endedAt?: number;
  review: Review;
  scoring: boolean;
  recordingDeleted: boolean;
  deleting: boolean;
  submit: (item: Cleanup) => Promise<void>;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [scope, setScope] = useState<Cleanup["scope"]>("audio");
  const [error, setError] = useState("");
  const audio = scope === "audio";
  const questions = review.questions.filter((q) => q.state === "active").length;
  const voices = review.answers.filter((a) => a.source === "voice").length;

  function open(next: Cleanup["scope"]) {
    setError("");
    setScope(next);
    dialog.current?.showModal();
  }
  async function confirm() {
    setError("");
    try {
      await submit({ session_id: id, scope });
      dialog.current?.close();
    } catch (e) {
      setError(e instanceof Error ? e.message : "删除失败，请重试。");
    }
  }

  return (
    <div className="deletion">
      <p className="note">
        {recordingDeleted
          ? "本场录音已删除，文字和已有成绩仍可查看。"
          : "本场资料默认保留在本机。"}
      </p>
      <div className="review-actions">
        {!recordingDeleted && (
          <button
            type="button"
            disabled={deleting}
            onClick={() => open("audio")}
          >
            只删录音
          </button>
        )}
        <button
          type="button"
          className="danger-link"
          disabled={deleting}
          onClick={() => open("session")}
        >
          删除整场
        </button>
      </div>
      <dialog
        className="deletion-dialog"
        aria-labelledby="deletion-title"
        aria-describedby="deletion-impact"
        ref={dialog}
        onCancel={(e) => {
          if (deleting) e.preventDefault();
        }}
      >
        <h3 id="deletion-title">
          {audio ? "只删除本场录音？" : "删除整场练习？"}
        </h3>
        <p className="note">
          会话 {id}
          <br />
          {endedAt && `结束于 ${new Date(endedAt).toLocaleString()}`}
        </p>
        <p>
          {questions} 题 · {review.answers.length} 段发言 · {voices} 段语音转录
        </p>
        <div id="deletion-impact">
          {scoring && (
            <p className="note">
              {audio
                ? "正在进行的文字评分将继续。"
                : "本场正在评分，删除后将取消本次评分，不再保存结果。"}
            </p>
          )}
          {audio ? (
            <>
              <p>
                停止回听，删除本机整场录音和片段位置，包括未转录、未定位和标为非回答的录音。此后不能回听或重新分析原声，导出不再含录音。
              </p>
              <p>
                保留题目、回答、复盘归属、各版评分报告和同题对照，仍可根据文字评分。
              </p>
            </>
          ) : (
            <>
              <p>
                删除本机这场练习的题目、原文、录音、复盘、开场快照、评分任务、全部成绩和各版评分报告。未保存的复盘修改也会丢失。
              </p>
              <p>
                此后无法查看、回听、分析、评分或导出本场。与本场相关的重练关联和对照也会移除。
              </p>
              <p>
                其他会话各自的题面、回答、录音和报告都会保留。可复用的练习配置不受影响。
              </p>
            </>
          )}
          <p className="deletion-warning">
            删除无法撤销。已另存的 ZIP 和其他副本不会同步删除。
          </p>
        </div>
        {error && (
          <p className="error" role="alert">
            {error}
          </p>
        )}
        <div className="review-actions">
          <button
            type="button"
            disabled={deleting}
            onClick={() => dialog.current?.close()}
          >
            取消删除
          </button>
          <button
            type="button"
            className="danger"
            disabled={deleting}
            onClick={() => void confirm()}
          >
            {deleting ? "正在删除…" : audio ? "确认只删录音" : "确认删除整场"}
          </button>
        </div>
      </dialog>
    </div>
  );
}
