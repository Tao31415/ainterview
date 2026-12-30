import { useQueryClient } from "@tanstack/react-query";
import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

const unavailable = {
  deleted: "录音已删除，无法回听。",
  unlocated: "缺少可靠的录音位置，无法准确回听。",
  missing: "找不到本场录音文件。",
  invalid_range: "这段原声超出了录音文件的范围。",
  incomplete: "这段原声没有完整保存。",
  unreadable: "无法读取本场录音文件。",
};

export type Recording =
  | { status: keyof typeof unavailable }
  | {
      status: "ready";
      sample_rate: number;
      start_sample: number;
      end_sample: number;
    };

type Selection =
  | { mid: number; state: "loading" | "error" | "changed" }
  | {
      mid: number;
      state: "playing";
      clock: AudioContext;
      started: number;
      duration: number;
    };

export type AnswerPlayer = ReturnType<typeof useAnswerPlayback>;

// One playback owner per review. A fetch can be aborted, but decodeAudioData
// may still resolve after a switch. Never connect a superseded source.
export function useAnswerPlayback(session: string, busy: boolean) {
  const client = useQueryClient();
  const current = useRef<{ mid: number; request: AbortController }>();
  const [selection, setSelection] = useState<Selection>();

  const stop = useCallback((mid?: number) => {
    if (mid !== undefined && current.current?.mid !== mid) return;
    current.current?.request.abort();
    current.current = undefined;
    setSelection(undefined);
  }, []);

  useLayoutEffect(() => {
    if (busy) stop();
    return stop;
  }, [busy, stop]);

  async function play(mid: number, owner = session) {
    stop();
    if (busy) return;
    const request = new AbortController();
    current.current = { mid, request };
    const { signal } = request;
    setSelection({ mid, state: "loading" });
    try {
      const ctx = new AudioContext();
      const source = ctx.createBufferSource();
      signal.addEventListener(
        "abort",
        () => {
          if (source.onended) {
            source.onended = null;
            source.stop();
            source.disconnect();
          }
          void ctx.close();
        },
        { once: true },
      );
      await ctx.resume();
      if (signal.aborted) return;
      const response = await fetch(
        `/sessions/${encodeURIComponent(owner)}/messages/${mid}/audio`,
        { signal, cache: "no-store" },
      );
      if (signal.aborted) return;
      if (response.status === 404) {
        stop();
        setSelection({ mid, state: "changed" });
        void client.invalidateQueries({ queryKey: ["session", owner] });
        return;
      }
      if (!response.ok) throw new Error("audio unavailable");
      const wav = await response.arrayBuffer();
      if (signal.aborted) return;
      const buffer = await ctx.decodeAudioData(wav);
      if (signal.aborted) return;
      source.buffer = buffer;
      source.connect(ctx.destination);
      const started = ctx.currentTime;
      source.start();
      source.onended = () => {
        if (!signal.aborted) stop();
      };
      setSelection({
        mid,
        state: "playing",
        clock: ctx,
        started,
        duration: buffer.duration,
      });
    } catch {
      if (!signal.aborted) {
        stop();
        setSelection({ mid, state: "error" });
      }
    }
  }

  return { selection, stop, play, busy };
}

function Progress({
  clock,
  started,
  duration,
}: Extract<Selection, { state: "playing" }>) {
  const bar = useRef<HTMLProgressElement>(null);
  useEffect(() => {
    const timer = window.setInterval(() => {
      if (bar.current) bar.current.value = clock.currentTime - started;
    }, 100);
    return () => window.clearInterval(timer);
  }, [clock, started]);
  return <progress aria-label="回听进度" ref={bar} value={0} max={duration} />;
}

export function AnswerAudio({
  mid,
  session,
  recording,
  player,
}: {
  mid: number;
  session?: string;
  recording?: Recording;
  player: AnswerPlayer;
}) {
  const info = useId();
  const { selection, busy, stop, play } = player;
  const state = selection?.mid === mid ? selection.state : undefined;
  const active = state === "loading" || state === "playing";
  const ready = recording?.status === "ready";
  useLayoutEffect(() => {
    // An unmounted row may no longer own the player after a switch.
    if (!ready) stop(mid);
    return () => stop(mid);
  }, [mid, ready, stop]);

  const reason = !ready
    ? unavailable[recording?.status ?? "unlocated"]
    : state === "changed"
      ? "录音已变化或无法读取，请核对文件后刷新。"
      : busy
        ? "练习正在使用音频，稍后可回听。"
        : "";
  const label =
    state === "playing"
      ? "停止回听"
      : state === "loading"
        ? "取消加载"
        : "回听原声";
  return (
    <div className="answer-audio" data-playing={state === "playing"}>
      <button
        type="button"
        disabled={!!reason}
        aria-describedby={info}
        onClick={() => (active ? stop() : void play(mid, session))}
      >
        <span aria-hidden="true">{active ? "■" : "▶"}</span>
        {label}
      </button>
      <span id={info} aria-live="polite">
        {reason ||
          (state === "error"
            ? "回听失败，请检查连接和播放权限后重试。"
            : state === "loading"
              ? "正在载入原声…"
              : ready &&
                `${state === "playing" ? "正在回听 · " : ""}${((recording.end_sample - recording.start_sample) / recording.sample_rate).toFixed(2)} 秒`)}
      </span>
      {selection?.mid === mid && selection.state === "playing" && (
        <Progress {...selection} />
      )}
    </div>
  );
}
