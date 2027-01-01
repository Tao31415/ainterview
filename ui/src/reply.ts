import type { AudioPipe } from "./audio";
import type { Envelope, ReplyState } from "./transport";

export function replyLabel(reply: ReplyState) {
  switch (reply.result) {
    case "resumable":
      return `第 ${reply.resume_from} 段尚未播放。继续会重新合成该段和后续内容。`;
    case "waiting":
      return "合成中断，正在确认上一段的播放进度。";
    case "unknown":
      return "无法确认播放边界，未自动续播。请阅读已生成的文字。";
    case "failed":
      return "语音合成失败，可以阅读文字继续作答。";
    case "incomplete":
      return "回复生成中断，已停止播报。下方是未完成的文字。";
    case "disconnected":
      return "连接中断，未自动恢复播报。";
    case "restart":
      return "Core 已重启，无法确认上次播报进度，未自动续播。";
    default:
      return reply.fallback ? "首段合成失败，已改为整段播报。" : "";
  }
}

// One player per reply or explicit resume. Decode in wire order but let
// successive segments queue on the same AudioContext before earlier audio ends.
export function replyPlayer(
  session: string,
  id: number,
  from: number,
  pipe: AudioPipe,
  send: (event: Envelope) => void,
  attempt: number,
  limited: boolean,
) {
  let next = from;
  let confirmed = from - 1;
  let started = confirmed;
  let closed = false;
  let decoding = Promise.resolve();
  let playedSamples = 0;
  let reported = 0;
  // All decoders and PCM buffers feed one monotonically increasing clock
  // per attempt. Never count queued, discarded or stopped sources.
  function progress(samples: number) {
    if (closed) return;
    playedSamples += samples;
    if (playedSamples - reported < 4800) return;
    reported = playedSamples;
    send({
      type: "audio.progress",
      data: {
        session_id: session,
        reply_id: id,
        attempt,
        played_samples: playedSamples,
      },
    });
  }

  function report(index: number, result: "ready" | "unknown") {
    send({
      type: "audio.playback",
      data: {
        session_id: session,
        reply_id: id,
        segment_index: index,
        result,
      },
    });
  }
  function stop() {
    if (closed) return;
    closed = true;
    if (started > confirmed) report(confirmed + 1, "unknown");
    pipe.stopPlayback();
  }
  function play(data: ArrayBuffer) {
    if (closed || data.byteLength < 8) return;
    const header = new DataView(data);
    if (header.getUint32(0) !== id) return;
    const index = header.getUint32(4);
    if (index < next) return;
    started = index;
    if (index !== next || data.byteLength === 8) return stop();
    decoding = decoding
      .then(() => {
        if (!closed) pipe.play(data.slice(8), limited ? progress : undefined);
      })
      .catch(stop);
  }
  function end(index: number) {
    if (closed || index < next) return;
    if (index !== next || index !== started) return stop();
    next++;
    decoding = decoding
      .then(async () => {
        if (closed) return;
        const { played } = await pipe.sealSegment();
        void played
          .then(() => {
            if (closed) return;
            if (index !== confirmed + 1) return stop();
            confirmed = index;
            report(index, "ready");
          })
          .catch(stop);
      })
      .catch(stop);
  }
  return { id, session, attempt, play, end, stop, duck: pipe.duck };
}
