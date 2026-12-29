import { useEffect, useState } from "react";
import type { Finalization } from "./transport";

const reasonText = {
  disconnected: "连接中断，语音未说完",
  timeout: "识别超时",
  restart: "Core 重启，未能恢复识别",
  recognition_failed: "语音识别失败",
  empty_transcript: "未识别到文字",
};

interface Props {
  info?: Finalization;
  waiting?: boolean;
  retry?: () => void;
}

export function FinalizationNotice({ info, waiting, retry }: Props) {
  const deadline = waiting && info?.pending ? info.deadline_at : 0;
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!deadline) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 250);
    return () => window.clearInterval(timer);
  }, [deadline]);

  if (!info && !waiting) return null;
  const missing = info?.missing ?? [];
  const remaining = Math.max(0, Math.ceil((deadline - now) / 1000));
  return (
    <div
      className="finalization"
      data-warning={!!info?.save_failed || missing.length > 0}
    >
      {waiting ? (
        <>
          {info?.pending ? (
            <>
              <p>
                还有 {info.pending} 段语音等待识别，
                {remaining ? `最多再等 ${remaining} 秒` : "正在核对结果"}。
              </p>
              <progress
                aria-label="收尾进度"
                value={info.total - info.pending}
                max={info.total}
              />
            </>
          ) : !info?.save_failed ? (
            <p>正在保存本场会话…</p>
          ) : null}
          {info?.save_failed && (
            <div role="alert">
              <p>收尾尚未保存。请检查本机存储空间或数据库占用情况后重试。</p>
              <button type="button" onClick={retry} disabled={!retry}>
                重试保存
              </button>
            </div>
          )}
        </>
      ) : (
        <p>
          收尾完成。
          {missing.length
            ? "已保留可用内容。"
            : info?.total
              ? "末句已保存。"
              : "本场会话已保存。"}
        </p>
      )}
      {missing.map(({ position, reason, before_end }) => (
        <p key={`${!!before_end}-${position}`}>
          {before_end ? "练习中" : "收尾时"}的第 {position} 段缺失（
          {reasonText[reason] ?? "无法恢复"}）。
        </p>
      ))}
    </div>
  );
}
