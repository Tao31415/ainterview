import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { type AudioPipe, createAudioPipe, preferredAudioFormat } from "./audio";
import {
  type Envelope,
  type Finalization,
  type SessionSnapshotData,
  type SessionStatusData,
  useTransport,
} from "./transport";

import { ConfigPanel } from "./ConfigPanel";
import { FinalizationNotice } from "./FinalizationNotice";
import { Readiness, deviceError, useReadiness } from "./Readiness";

interface Turn {
  id: number;
  role: string;
  text: string;
}

interface ScoreDimension {
  name: string;
  score: number;
}

interface ScoreResult {
  session_id: string;
  overall: number;
  dimensions: ScoreDimension[];
  created_at: number;
}

interface SessionSummary {
  session_id: string;
  started_at: number;
  ended_at: number;
  overall: number;
  scored: boolean;
}

interface SessionMessage {
  id: number;
  role: string;
  text: string;
}

interface SessionDetail {
  finalization?: Finalization;
  session_id: string;
  messages: SessionMessage[];
  score: ScoreResult | null;
}

async function fetchHealth(): Promise<string> {
  const controller = new AbortController();
  const timer = window.setTimeout(() => controller.abort(), 3000);
  try {
    const res = await fetch("/healthz", { signal: controller.signal });
    if (!res.ok || (await res.text()).trim() !== "ok")
      throw new Error("Core 未响应");
    return "ok";
  } finally {
    window.clearTimeout(timer);
  }
}

async function fetchSessions(): Promise<SessionSummary[]> {
  const res = await fetch("/sessions");
  if (!res.ok) {
    throw new Error(`sessions fetch failed: ${res.status}`);
  }
  return res.json();
}

async function fetchSessionDetail(sessionID: string): Promise<SessionDetail> {
  const res = await fetch(`/sessions/${encodeURIComponent(sessionID)}`);
  if (!res.ok) {
    throw new Error(`session detail fetch failed: ${res.status}`);
  }
  return res.json();
}

export default function App() {
  const health = useQuery({
    queryKey: ["health"],
    queryFn: fetchHealth,
    retry: false,
    refetchInterval: 3000,
  });
  const readiness = useReadiness();
  const audioPipeRef = useRef<AudioPipe | null>(null);
  const [micOn, setMicOn] = useState(false);
  const [events, setEvents] = useState<Envelope[]>([]);
  const sessionRef = useRef("");
  const activeRef = useRef(false);
  const controlRef = useRef(false);
  const [control, setControl] = useState(false);
  const scoreRequest = useRef(0);
  const [message, setMessage] = useState("");
  const [audioError, setAudioError] = useState<string | null>(null);
  const [transcript, setTranscript] = useState<Turn[]>([]);
  const [score, setScore] = useState<ScoreResult | null | undefined>(undefined);
  const [scoring, setScoring] = useState(false);
  const [scoreError, setScoreError] = useState<string | null>(null);
  const [hasEndedSession, setHasEndedSession] = useState(false);
  const [finalization, setFinalization] = useState<Finalization>();
  const endingRef = useRef("");
  const [sessionStatus, setSessionStatus] = useState("idle");
  const [selectedId, setSelectedId] = useState("");
  const historyQuery = useQuery({
    queryKey: ["sessions"],
    queryFn: fetchSessions,
  });
  const history = historyQuery.data ?? [];
  const detailQuery = useQuery({
    queryKey: ["session", selectedId],
    queryFn: () => fetchSessionDetail(selectedId),
    enabled: !!selectedId,
  });
  const selectedSession = detailQuery.data;
  const historyError =
    historyQuery.error?.message ?? detailQuery.error?.message;
  const turnIdRef = useRef(0);
  const scoringRef = useRef(false);
  const { status, send, sendBinary } = useTransport({
    onEvent: receiveEvent,
    onBinary(data) {
      if (activeRef.current) audioPipeRef.current?.play(data);
    },
    onDisconnect() {
      readiness.disconnect();
      activeRef.current = false;
      controlRef.current = false;
      setControl(false);
      audioPipeRef.current?.stopPlayback();
    },
  });

  useEffect(() => () => audioPipeRef.current?.stop(), []);

  async function startAudio() {
    if (!activeRef.current || audioPipeRef.current) return;
    setAudioError(null);
    const pipe = createAudioPipe((data) => {
      if (activeRef.current && audioPipeRef.current === pipe) sendBinary(data);
    });
    audioPipeRef.current = pipe;
    setMicOn(true);
    try {
      await pipe.start();
    } catch (err) {
      if (audioPipeRef.current !== pipe) return;
      stopAudio();
      const message = deviceError("mic", err);
      readiness.update("mic", { state: "failed", message });
    }
  }

  function stopAudio() {
    audioPipeRef.current?.stop();
    audioPipeRef.current = null;
    setMicOn(false);
  }

  function sendChat() {
    const text = message.trim();
    if (text && status === "open" && activeRef.current) {
      send({
        type: "chat.send",
        data: { text, text_only: !audioPipeRef.current },
      });
      setMessage("");
    }
  }

  function endSession() {
    if (!activeRef.current) return;
    activeRef.current = false;
    stopAudio();
    endingRef.current = sessionRef.current;
    setSessionStatus("finalizing");
    setMessage("");
    requestEnd();
  }

  function requestEnd() {
    send({ type: "session.end", data: { session_id: sessionRef.current } });
  }

  function beginScoring() {
    scoreRequest.current++;
    setScoreError(null);
    scoringRef.current = true;
    setScoring(true);
  }

  function rerunScore() {
    if (status !== "open" || scoring || activeRef.current || noAnswers) return;
    beginScoring();
    send({ type: "score.rerun" });
  }

  const bargeInCount = useMemo(
    () => events.filter((env) => env.type === "barge-in").length,
    [events],
  );

  function restoreSession(
    data: SessionStatusData,
    messages: Turn[],
    isControl: boolean,
  ) {
    const active = data.status === "active" && isControl;
    if (!active || data.session_id !== sessionRef.current) {
      stopAudio();
      setAudioError(null);
      setMessage("");
      setSelectedId("");
    }
    endingRef.current = data.status === "finalizing" ? data.session_id : "";
    setFinalization(data.finalization);
    sessionRef.current = data.session_id;
    activeRef.current = active;
    controlRef.current = isControl;
    setControl(isControl);
    setSessionStatus(data.status);
    setTranscript(messages);
    const ended = data.status === "idle" && data.session_id !== "";
    setHasEndedSession(ended);
    scoringRef.current = false;
    setScoring(false);
    setScoreError(null);
    const request = ++scoreRequest.current;
    setScore(ended ? undefined : null);
    if (ended) {
      fetchSessionDetail(data.session_id)
        .then((detail) => {
          if (request === scoreRequest.current) setScore(detail.score);
        })
        .catch((err) => {
          if (request === scoreRequest.current)
            setScoreError(err instanceof Error ? err.message : String(err));
        });
    }
    void historyQuery.refetch();
  }

  // Process control and binary frames in arrival order. React may batch the
  // render, so the session and playback gates must change synchronously.
  function receiveEvent(env: Envelope) {
    if (env.type === "provider.result") {
      readiness.receive(env.data);
      return;
    }
    if (env.type === "session.snapshot") {
      const data = env.data as SessionSnapshotData;
      restoreSession(
        data,
        data.messages.map(({ role, text }) => ({
          id: ++turnIdRef.current,
          role,
          text,
        })),
        data.control,
      );
      setEvents([env]);
      return;
    }
    if (env.type === "session.status") {
      const data = env.data as SessionStatusData;
      if (data.status === "active" && data.session_id === endingRef.current)
        return;
      if (data.session_id !== sessionRef.current) {
        restoreSession(data, [], data.control);
        setEvents([env]);
      } else {
        const active = data.status === "active" && data.control;
        activeRef.current = active;
        controlRef.current = data.control;
        setControl(data.control);
        setSessionStatus(data.status);
        setFinalization(data.finalization);
        if (!active) {
          stopAudio();
          setAudioError(null);
          setMessage("");
        }
        setEvents((prev) => [...prev, env]);
      }
      return;
    }
    const data = env.data as
      | {
          session_id?: string;
          text?: string;
          message?: string;
          kind?: "llm" | "tts" | "asr" | "readonly";
        }
      | undefined;
    if (env.type === "score.result") {
      void historyQuery.refetch();
      if (data?.session_id === selectedId) void detailQuery.refetch();
    }
    if (data?.session_id && data.session_id !== sessionRef.current) return;
    setEvents((prev) => [...prev, env]);
    switch (env.type) {
      case "chat.accepted":
      case "asr.result": {
        const text = data?.text;
        if (text) {
          const turn = { id: ++turnIdRef.current, role: "user", text };
          setTranscript((prev) => [...prev, turn]);
        }
        break;
      }
      case "llm.delta": {
        if (!activeRef.current) break;
        const text = data?.text ?? "";
        const id = ++turnIdRef.current;
        setTranscript((prev) => {
          const last = prev.at(-1);
          if (last?.role === "assistant") {
            return [...prev.slice(0, -1), { ...last, text: last.text + text }];
          }
          return [...prev, { id, role: "assistant", text }];
        });
        break;
      }
      case "barge-in":
        audioPipeRef.current?.stopPlayback();
        break;
      case "session.idle": {
        const idle = env.data as SessionSnapshotData & { scoring: boolean };
        endingRef.current = "";
        setFinalization(idle.finalization);
        if (idle.messages) {
          setTranscript(
            idle.messages.map(({ role, text }) => ({
              id: ++turnIdRef.current,
              role,
              text,
            })),
          );
        }
        activeRef.current = false;
        controlRef.current = false;
        setControl(false);
        stopAudio();
        setSessionStatus("idle");
        setHasEndedSession(true);
        if (idle.scoring) beginScoring();
        else {
          scoringRef.current = false;
          setScoring(false);
          setScore(null);
        }
        void historyQuery.refetch();
        break;
      }
      case "score.result":
        scoreRequest.current++;
        setScore(env.data as ScoreResult);
        scoringRef.current = false;
        setScoring(false);
        setScoreError(null);
        break;
      case "error":
        if (
          data?.kind === "llm" ||
          data?.kind === "tts" ||
          data?.kind === "asr"
        ) {
          readiness.update(data.kind, {
            state: "failed",
            message: data.message,
          });
        } else if (data?.kind === "readonly") {
          setAudioError(data.message ?? "当前页面不可操作。");
        } else if (scoringRef.current) {
          setScoreError(data?.message ?? "评分失败");
          scoringRef.current = false;
          setScoring(false);
        } else {
          setAudioError(data?.message ?? "请求失败，请重新检查配置。");
        }
        break;
    }
  }

  const noAnswers =
    hasEndedSession &&
    !transcript.some((turn) => turn.role === "user" && turn.text.trim());
  const connected = status === "open";
  const active = connected && sessionStatus === "active" && control;
  const occupied = connected && sessionStatus === "active" && !control;
  const finalizing = sessionStatus === "finalizing";
  const canStart =
    !finalizing && connected && health.isSuccess && readiness.textReady;

  return (
    <main className="container">
      <header className="masthead">
        <h1>
          <img src="/wave.svg" width={36} height={36} alt="" />
          AI 面试机
        </h1>
        <div className="connection">
          <span data-testid="audio-format">
            {preferredAudioFormat() === "pcm"
              ? "PCM 48kHz 回退"
              : "Opus 48kHz（WebCodecs）"}
          </span>
          <span>
            双工通道
            {connected
              ? "已连接"
              : status === "reconnecting"
                ? "重连中…"
                : "连接中…"}
          </span>
        </div>
      </header>
      <div
        className={
          active || canStart || finalizing ? "workspace ready" : "workspace"
        }
      >
        <div className="practice">
          <Readiness
            readiness={readiness}
            health={health.status}
            connected={connected}
            recording={micOn}
            retryCore={() => void health.refetch()}
            send={send}
          />
          <section className="panel">
            <div className="section-heading">
              <h2>面试练习</h2>
              <span className="hint">
                {sessionStatus === "active"
                  ? control
                    ? "进行中 · 控制页"
                    : "进行中 · 只读"
                  : finalizing
                    ? "收尾中"
                    : "空闲"}
              </span>
            </div>
            <p className="hint" aria-live="polite">
              {!connected || !health.isSuccess
                ? "等待连接 Core…"
                : finalizing
                  ? "已停止录音和播报，收尾完成后即可开始下一场。"
                  : occupied
                    ? "已有控制页正在进行会话，当前页面仅可查看历史；控制页断开后可再次点击「开始会话」继续本场。"
                    : active
                      ? micOn
                        ? "麦克风已开启，可随时打断面试官。"
                        : "可以输入文字，关闭麦克风时仅接收文字回复。"
                      : !readiness.textReady
                        ? "先配置并检查对话生成，再开始会话。"
                        : readiness.voiceReady
                          ? "语音与文字均可使用，开始后可开启麦克风。"
                          : "可以开始文字练习，语音还需完成其余检查。"}
            </p>
            <div aria-live="polite">
              <FinalizationNotice
                info={finalization}
                waiting={finalizing}
                retry={connected ? requestEnd : undefined}
              />
            </div>
            <div className="actions">
              <button
                type="button"
                className="primary"
                onClick={() => send({ type: "session.start" })}
                disabled={!canStart}
              >
                开始会话
              </button>
              <button type="button" onClick={endSession} disabled={!active}>
                结束会话
              </button>
              <button
                type="button"
                onClick={micOn ? stopAudio : startAudio}
                disabled={!micOn && (!active || !readiness.voiceReady)}
              >
                {micOn ? "关闭麦克风" : "开启麦克风"}
              </button>
            </div>
            <p className="note" data-testid="barge-in">
              打断触发：{bargeInCount > 0 ? `已触发 ${bargeInCount} 次` : "无"}
            </p>
            {audioError ? (
              <p className="error" data-testid="audio-error">
                {audioError}
              </p>
            ) : null}

            <div className="chat-entry">
              <input
                type="text"
                value={message}
                placeholder="输入消息…"
                disabled={!active}
                onChange={(e) => setMessage(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.nativeEvent.isComposing)
                    sendChat();
                }}
              />
              <button type="button" onClick={sendChat} disabled={!active}>
                发送
              </button>
            </div>
            <h3>转录</h3>
            <div data-testid="transcript" className="transcript">
              {transcript.length === 0
                ? "（暂无对话）"
                : transcript.map((turn) => (
                    <div key={turn.id} className={`turn turn-${turn.role}`}>
                      <span className="turn-role">{turn.role}</span>
                      <span className="turn-text">{turn.text}</span>
                    </div>
                  ))}
            </div>
          </section>
          <section className="panel">
            <h2>面试评分</h2>
            <div className="score" data-testid="score-panel">
              {scoring ? (
                <p>评分中…</p>
              ) : scoreError ? (
                <p className="error" data-testid="score-error">
                  评分失败：{scoreError}
                </p>
              ) : score === undefined ? (
                <p>评分加载中…</p>
              ) : score === null ? (
                <p data-testid="score-empty">
                  {noAnswers ? "没有有效回答，无需评分。" : "暂无评分"}
                </p>
              ) : (
                <>
                  <p className="score-overall" data-testid="score-overall">
                    总分：{score.overall.toFixed(1)}
                  </p>
                  <ul className="score-dimensions">
                    {score.dimensions.map((dimension) => (
                      <li key={dimension.name} className="score-row">
                        <span>{dimension.name}</span>
                        <span>{dimension.score.toFixed(1)}</span>
                      </li>
                    ))}
                  </ul>
                  <p className="note">
                    会话 {score.session_id} ·{" "}
                    {new Date(score.created_at).toLocaleString()}
                  </p>
                </>
              )}
              <button
                type="button"
                onClick={rerunScore}
                disabled={
                  status !== "open" || scoring || !hasEndedSession || noAnswers
                }
              >
                重新评分
              </button>

              <h3>历史会话</h3>
              {historyError ? (
                <p className="error">历史加载失败：{historyError}</p>
              ) : null}
              {history.length === 0 ? (
                <p className="note">暂无历史会话</p>
              ) : (
                <ul className="history-list">
                  {history.map((item) => (
                    <li key={item.session_id}>
                      <button
                        type="button"
                        className="history-item"
                        onClick={() => setSelectedId(item.session_id)}
                      >
                        {new Date(item.ended_at).toLocaleString()} ·{" "}
                        {item.scored
                          ? `总分 ${item.overall.toFixed(1)}`
                          : "未评分"}
                      </button>
                    </li>
                  ))}
                </ul>
              )}
              {selectedSession ? (
                <div className="history-detail" data-testid="history-detail">
                  <h4>历史会话 {selectedSession.session_id}</h4>
                  <FinalizationNotice info={selectedSession.finalization} />
                  {selectedSession.score ? (
                    <>
                      <p>总分：{selectedSession.score.overall.toFixed(1)}</p>
                      <ul className="score-dimensions">
                        {selectedSession.score.dimensions.map((dimension) => (
                          <li key={dimension.name} className="score-row">
                            <span>{dimension.name}</span>
                            <span>{dimension.score.toFixed(1)}</span>
                          </li>
                        ))}
                      </ul>
                    </>
                  ) : (
                    <p>未评分</p>
                  )}
                  <ul className="history-messages">
                    {selectedSession.messages.map((message) => (
                      <li key={message.id}>
                        <span className="turn-role">{message.role}</span>{" "}
                        <span>{message.text}</span>
                      </li>
                    ))}
                  </ul>
                  <button type="button" onClick={() => setSelectedId("")}>
                    关闭
                  </button>
                </div>
              ) : null}
            </div>
          </section>
          <details className="panel">
            <summary>事件流</summary>
            <pre data-testid="events">
              {events.length === 0
                ? "暂无事件"
                : events.map((env) => JSON.stringify(env)).join("\n")}
            </pre>
          </details>
        </div>
        <ConfigPanel />
      </div>
    </main>
  );
}
