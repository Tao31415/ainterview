import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import type { Review, ReviewMessage } from "./ReviewPanel";

const reasons = {
  text: "文字补充，不计入语音。",
  ignored: "已标为非回答，不计入。",
  unknown: "发言来源未知，无法确认是语音。",
  deleted: "录音已删除。",
  unlocated: "缺少可靠的录音位置或采样率。",
  missing: "找不到本场录音文件。",
  invalid_range: "录音范围越界，无法核实整段。",
  incomplete: "这段录音没有完整保存。",
  unreadable: "无法读取录音文件。",
  changed: "录音已变化，未通过校验。",
  no_characters: "转录没有可计数的文字。",
  no_signal: "未检测到高于阈值的声音。",
};

type Metrics = {
  characters: number;
  duration_ms: number;
  characters_per_minute: number;
  pause_count: number;
  pause_ms: number;
};
type Delivery = {
  session_id: string;
  review_version: number;
  missing_count: number;
  total: Metrics | null;
  segments: ({ message_id: number } & (
    | { status: "measured"; metrics: Metrics }
    | { status: keyof typeof reasons; metrics: null }
  ))[];
};

type Props = {
  id: string;
  review: Review;
  messages: ReviewMessage[];
};

const rate = (m: Metrics) => m.characters_per_minute.toFixed(1);
const duration = (m: Metrics) =>
  m.duration_ms < 10 ? "不足 0.01" : (m.duration_ms / 1000).toFixed(2);

function Results({ id, review, messages }: Props) {
  const query = useQuery({
    queryKey: ["session", id, "delivery", review.version],
    queryFn: async ({ signal }): Promise<Delivery> => {
      const res = await fetch(`/sessions/${encodeURIComponent(id)}/delivery`, {
        signal,
        cache: "no-store",
      });
      if (!res.ok) throw new Error("无法读取表达分析");
      const data: Delivery = await res.json();
      if (data.session_id !== id || data.review_version !== review.version)
        throw new Error("复盘已变化");
      return data;
    },
    gcTime: 0,
    retry: false,
  });
  if (query.isFetching)
    return <p aria-live="polite">正在本机核对原声和转录…</p>;
  if (query.isError || !query.data)
    return (
      <p className="error" role="alert">
        暂时无法核对本场录音与复盘。{" "}
        <button type="button" onClick={() => void query.refetch()}>
          重试分析
        </button>
      </p>
    );
  const { total, segments, missing_count } = query.data;
  const count = segments.filter((s) => s.metrics).length;
  const voice = review.answers.filter((a) => a.source === "voice").length;
  const lookup = new Map(
    messages.filter((m) => m.role === "user").map((m) => [m.id, m.text]),
  );
  return (
    <>
      {total ? (
        <div className="delivery-total">
          <div>
            <span>语速</span>
            <strong>{rate(total)} 字/分钟</strong>
          </div>
          <div>
            <span>段内停顿</span>
            <strong>
              {total.pause_count} 次 · {total.pause_ms} 毫秒
            </strong>
          </div>
          <p>
            计入 {count} / {voice} 段语音转录 · {total.characters} 字 ·{" "}
            {duration(total)} 秒
          </p>
        </div>
      ) : (
        <p aria-live="polite">
          {segments.length && segments.every((s) => s.status === "text")
            ? "本场只有文字回答"
            : segments.length
              ? "没有可核实的语音与转录"
              : "本场没有练习者发言"}
          ，无法测量语速和停顿。
        </p>
      )}
      {missing_count > 0 && (
        <p className="hint">另有 {missing_count} 段输入缺失，未计入。</p>
      )}
      {segments.length > 0 && (
        <ul aria-label="逐段测量范围">
          {segments.map((s) => (
            <li key={s.message_id} data-segment={s.message_id}>
              <span>
                发言 {s.message_id}
                {s.status !== "ignored" &&
                  ` · ${lookup.get(s.message_id) ?? ""}`}
              </span>
              {s.metrics ? (
                <>
                  <strong>{rate(s.metrics)} 字/分钟</strong> · 停顿{" "}
                  {s.metrics.pause_count} 次，共 {s.metrics.pause_ms} 毫秒
                  <small>
                    {s.metrics.characters} 字 · {duration(s.metrics)} 秒
                  </small>
                </>
              ) : (
                reasons[s.status]
              )}
            </li>
          ))}
        </ul>
      )}
      <details>
        <summary>计算口径</summary>
        <p>
          按已保存的复盘统计，含归属待确认的语音。仅计可核实的练习者原声与转录，排除面试官发言和非回答。
        </p>
        <p>
          语速为转录总字数除以录音总分钟数，时长包含段内停顿。汉字、其他文字的字母和十进制数字各计一字，标点和空格不计。
        </p>
        <p>
          每 10 毫秒检查一次音量。两次有声之间，连续至少 150
          毫秒的低音量记为一次停顿（16 位 PCM 均方根不超过
          500）。不计首尾静音和段间等待。噪声和识别误差会影响结果。
        </p>
      </details>
      {voice > 0 && (
        <button type="button" onClick={() => void query.refetch()}>
          重新测量
        </button>
      )}
    </>
  );
}

export function DeliveryPanel({
  deleted,
  ...props
}: Props & { deleted: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <details
      className="delivery"
      data-testid="delivery"
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary>
        表达分析 <small>语速与停顿 · 不计入内容分</small>
      </summary>
      {deleted ? (
        <p>录音已删除，无法再测量语速和停顿。已有内容报告仍可查看。</p>
      ) : (
        open && <Results {...props} />
      )}
    </details>
  );
}
