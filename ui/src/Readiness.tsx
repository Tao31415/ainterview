import { useEffect, useRef, useState } from "react";
import { checkMicrophone, checkPlayback } from "./audio";
import type { Envelope } from "./transport";

const capabilities = {
  llm: "对话生成",
  mic: "麦克风",
  playback: "播放",
  asr: "语音识别",
  tts: "语音合成",
};
type Capability = keyof typeof capabilities;
type Provider = "asr" | "llm" | "tts";
type Device = "mic" | "playback";
type Check = { state: "checking" | "ready" | "failed"; message?: string };
type Checks = Partial<Record<Capability, Check>>;

export function deviceError(kind: Device, reason: unknown) {
  const name = reason instanceof Error ? reason.name : "";
  if (kind === "mic") {
    if (name === "NotAllowedError" || name === "SecurityError")
      return "麦克风权限被拒绝。请在浏览器的网站设置中允许访问，或先用文字练习。";
    if (name === "NotFoundError") return "找不到麦克风，请连接输入设备后重试。";
    if (name === "NotReadableError")
      return "麦克风可能被占用，请关闭占用它的应用后重试。";
    return "无法开启麦克风，请检查输入设备、网站权限和浏览器音频支持。";
  }
  if (name === "NotSupportedError")
    return "浏览器不支持 Opus 解码，可用 ?audio=pcm 重试。";
  return "无法播放提示音，请允许网站播放声音并检查输出设备。";
}

export function useReadiness() {
  const [checks, setChecks] = useState<Checks>({});
  const devices = useRef(new Map<Device, AbortController>());
  useEffect(() => {
    const active = devices.current;
    return () => {
      for (const controller of active.values()) controller.abort();
    };
  }, []);

  function update(kind: Capability, check: Check) {
    setChecks((prev) => ({ ...prev, [kind]: check }));
  }

  function receive(data: unknown) {
    const { kind, ok, message } = data as {
      kind: Provider;
      ok: boolean;
      message?: string;
    };
    update(kind, ok ? { state: "ready" } : { state: "failed", message });
  }

  function disconnect() {
    setChecks(({ mic, playback }) => ({ mic, playback }));
  }

  function cancelDevice(kind: Device) {
    devices.current.get(kind)?.abort();
    devices.current.delete(kind);
    setChecks((prev) => ({ ...prev, [kind]: undefined }));
  }

  async function checkDevice(kind: Device) {
    const controller = new AbortController();
    devices.current.set(kind, controller);
    const timeout = window.setTimeout(
      () => {
        controller.abort();
        update(kind, {
          state: "failed",
          message:
            kind === "mic"
              ? "检查超时，请确认麦克风授权后重试。"
              : "播放超时，请允许网站播放声音后重试。",
        });
      },
      kind === "mic" ? 20000 : 5000,
    );
    controller.signal.addEventListener(
      "abort",
      () => window.clearTimeout(timeout),
      { once: true },
    );
    try {
      await (kind === "mic" ? checkMicrophone : checkPlayback)(
        controller.signal,
      );
      if (!controller.signal.aborted) update(kind, { state: "ready" });
    } catch (err) {
      if (!controller.signal.aborted)
        update(kind, { state: "failed", message: deviceError(kind, err) });
    } finally {
      window.clearTimeout(timeout);
      if (devices.current.get(kind) === controller)
        devices.current.delete(kind);
    }
  }

  function run(kind: Capability, send: (env: Envelope) => void) {
    if (checks[kind]?.state === "checking") return;
    update(kind, { state: "checking" });
    if (kind === "mic" || kind === "playback") void checkDevice(kind);
    else send({ type: "provider.check", data: { kind } });
  }
  return {
    checks,
    run,
    cancelDevice,
    receive,
    disconnect,
    update,
    textReady: checks.llm?.state === "ready",
    voiceReady: Object.keys(capabilities).every(
      (kind) => checks[kind as Capability]?.state === "ready",
    ),
  };
}

interface ReadinessProps {
  readiness: ReturnType<typeof useReadiness>;
  health: "pending" | "error" | "success";
  connected: boolean;
  recording: boolean;
  retryCore: () => void;
  send: (env: Envelope) => void;
}

export function Readiness({
  readiness,
  health,
  connected,
  recording,
  retryCore,
  send,
}: ReadinessProps) {
  const { checks, run, cancelDevice } = readiness;
  return (
    <section className="panel checks" aria-labelledby="checks-title">
      <h2 id="checks-title">练习前检查</h2>
      <p className="hint">文字练习只需对话生成。使用语音前，请完成其余检查。</p>
      <div className="check-row" data-testid="health">
        <strong>Core 进程</strong>
        <span
          className="check-state"
          data-state={
            health === "success"
              ? "ready"
              : health === "error"
                ? "failed"
                : "checking"
          }
        >
          {health === "success"
            ? "在线"
            : health === "error"
              ? "离线"
              : "检查中…"}
        </span>
        <button
          type="button"
          disabled={health === "pending"}
          onClick={retryCore}
          aria-label="重试 Core 进程"
        >
          {health === "error" ? "重试" : "刷新"}
        </button>
        {health === "error" && (
          <p className="error">
            无法连接本机 Core，请确认进程已启动并检查端口。
          </p>
        )}
      </div>
      {(Object.keys(capabilities) as Capability[]).map((kind) => {
        const item = checks[kind];
        const device = kind === "mic" || kind === "playback";
        const canCancel = device && item?.state === "checking";
        const label = capabilities[kind];
        const action = canCancel
          ? "取消"
          : item?.state === "failed"
            ? "重试"
            : item?.state === "ready"
              ? "复查"
              : "检查";
        return (
          <div className="check-row" key={kind} data-testid={`check-${kind}`}>
            <strong>{label}</strong>
            <span
              className="check-state"
              data-state={item?.state}
              aria-live="polite"
            >
              {item?.state === "ready"
                ? "可用"
                : item?.state === "failed"
                  ? "未通过"
                  : item?.state === "checking"
                    ? "检查中…"
                    : "待检查"}
            </span>
            <button
              type="button"
              aria-label={canCancel ? `取消${label}检查` : action + label}
              disabled={
                device
                  ? recording && !canCancel
                  : !connected || item?.state === "checking"
              }
              onClick={() => (canCancel ? cancelDevice(kind) : run(kind, send))}
            >
              {action}
            </button>
            {item?.message && (
              <p className="error" role="alert">
                {item.message}
              </p>
            )}
          </div>
        );
      })}
      <p className="note">
        麦克风检查后立即释放，不上传录音。播放检查会发出短提示音。模型检查使用已保存的配置和固定样本，可能产生费用，不计入历史。
      </p>
    </section>
  );
}
