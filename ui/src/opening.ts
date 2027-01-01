import { createAudioPipe } from "./audio";
import type { Opening } from "./transport";

export function openingLabel(o: Opening): string {
  if (o.message) return o.message;
  if (o.text === "pending") return "正在准备首题，可随时打断。";
  if (o.text === "skipped") return "已跳过首题。";
  if (o.audio === "pending") return "首题播报中，可随时打断。";
  if (o.audio === "ready") return "首题播报完成。";
  return "首题已就绪。";
}

// This player never requests a microphone. A denied or late capture grant
// must not discard the question or prevent a playback-only retry.
export function openingPlayer(
  session: string,
  id: string,
  report: (result: "ready" | "failed") => void,
) {
  let closed = false;
  const pipe = createAudioPipe(
    () => {},
    () => finish("failed"),
  );
  function stop() {
    if (closed) return;
    closed = true;
    pipe.stop();
  }
  function finish(result: "ready" | "failed") {
    if (closed) return;
    stop();
    report(result);
  }
  return {
    session,
    id,
    duck: pipe.duck,
    stop,
    play(data: ArrayBuffer) {
      if (closed) return;
      try {
        pipe.play(data);
      } catch {
        finish("failed");
      }
    },
    async end() {
      if (closed) return;
      try {
        await pipe.drainPlayback();
        finish("ready");
      } catch {
        finish("failed");
      }
    },
  };
}
