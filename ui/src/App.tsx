import { useQuery } from "@tanstack/react-query";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { type AudioPipe, createAudioPipe, preferredAudioFormat } from "./audio";
import {
  type Envelope,
  type Finalization,
  type Opening,
  type ReplyState,
  type RetakeSource,
  type SessionSnapshotData,
  type SessionStatusData,
  useTransport,
} from "./transport";

import { ConfigPanel } from "./ConfigPanel";
import { FinalizationNotice } from "./FinalizationNotice";
import { Readiness, deviceError, useReadiness } from "./Readiness";
import { RetakeOrigin } from "./Retake";
import { ScorePanel, useScoreUpdates } from "./ScorePanel";
import type { Cleanup } from "./SessionDeletion";
import { openingLabel, openingPlayer } from "./opening";

import { replyLabel, replyPlayer } from "./reply";

interface Turn {
  reply?: number;
  id: number;
  role: string;
  text: string;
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
  const [opening, setOpening] = useState<Opening>();
  const openingRef = useRef<Opening | undefined>(undefined);
  const player = useRef<ReturnType<typeof openingPlayer> | null>(null);
  const framed = useRef(false);
  const [duplex, setDuplex] = useState(false);
  const replyID = useRef(0);
  const playback = useRef<ReturnType<typeof replyPlayer> | null>(null);
  const playbackOnly = useRef<AudioPipe | null>(null);
  const [reply, setReply] = useState<ReplyState>();
  const [mode, setMode] = useState("whole");
  const enableMicOnStart = useRef(false);
  const [control, setControl] = useState(false);
  const scores = useScoreUpdates();
  const [message, setMessage] = useState("");
  const [budgetError, setBudgetError] = useState<string | null>(null);
  const [audioError, setAudioError] = useState<string | null>(null);
  const [transcript, setTranscript] = useState<Turn[]>([]);
  const [endedId, setEndedId] = useState("");
  const [finalization, setFinalization] = useState<Finalization>();
  const endingRef = useRef("");
  const [sessionStatus, setSessionStatus] = useState("idle");
  const [retake, setRetake] = useState<RetakeSource>();
  const onRetakeStarted = useRef<(() => void) | undefined>();
  const practicePanel = useRef<HTMLElement>(null);
  const [sessionPractice, setSessionPractice] = useState("");
  const [practiceConfigID, setPracticeConfigID] = useState("");
  const turnIdRef = useRef(0);
  const { status, send, sendBinary } = useTransport({
    onEvent: receiveEvent,
    onBinary(data) {
      if (!activeRef.current) return;
      if (player.current) player.current.play(data);
      else if (framed.current) playback.current?.play(data);
      else audioPipeRef.current?.play(data);
    },
    onDisconnect() {
      onRetakeStarted.current = undefined;
      readiness.disconnect();
      framed.current = false;
      setDuplex(false);
      clearReply();
      activeRef.current = false;
      stopOpening();
      setControl(false);
      audioPipeRef.current?.stopPlayback();
    },
  });

  useEffect(
    () => () => {
      playback.current?.stop();
      playbackOnly.current?.stop();
      audioPipeRef.current?.stop();
      player.current?.stop();
    },
    [],
  );

  function stopReply() {
    playback.current?.stop();
    playback.current = null;
    playbackOnly.current?.stop();
    playbackOnly.current = null;
  }

  const displayed = useRef("");
  useLayoutEffect(() => {
    const last = transcript.at(-1);
    if (
      !activeRef.current ||
      !last?.reply ||
      last.reply !== replyID.current ||
      !last.text
    )
      return;
    const signature = [sessionRef.current, last.reply, last.text.length].join(
      "-",
    );
    if (displayed.current === signature) return;
    displayed.current = signature;
    send({
      type: "reply.displayed",
      data: {
        session_id: sessionRef.current,
        reply_id: last.reply,
        length: [...last.text].length,
      },
    });
  }, [transcript, send]);

  function clearReply() {
    stopReply();
    replyID.current = 0;
    setReply(undefined);
  }

  function startReply(id: number, from: number, attempt = 1) {
    stopReply();
    // An explicit resume after reloading the control page needs no mic.
    if (!audioPipeRef.current)
      playbackOnly.current = createAudioPipe(
        () => {},
        () => playback.current?.stop(),
      );
    const pipe = audioPipeRef.current ?? playbackOnly.current;
    if (pipe)
      playback.current = replyPlayer(
        sessionRef.current,
        id,
        from,
        pipe,
        send,
        attempt,
        duplex && mode === "sentence",
      );
  }

  function resumeAudio() {
    if (
      !activeRef.current ||
      !reply?.resume_from ||
      reply.result !== "resumable" ||
      reply.reply_id !== replyID.current
    )
      return;
    const { session_id, reply_id, resume_from, attempt } = reply;
    startReply(reply_id, resume_from, attempt + 1);
    setReply({ ...reply, result: "sending" });
    send({
      type: "audio.resume",
      data: { session_id, reply_id, resume_from, attempt },
    });
  }

  function stopOpening() {
    enableMicOnStart.current = false;
    player.current?.stop();
    player.current = null;
  }

  function applyOpening(data: SessionStatusData, snapshot: boolean) {
    const current = data.opening;
    const previous = openingRef.current;
    openingRef.current = current;
    setOpening(current);
    if (
      !snapshot &&
      current?.text === "ready" &&
      previous?.text !== "ready" &&
      current.question
    ) {
      const question = {
        id: ++turnIdRef.current,
        role: "assistant",
        text: current.question,
      };
      setTranscript((prev) => [question, ...prev]);
    }
    const auto = enableMicOnStart.current;
    enableMicOnStart.current = false;
    if (
      !activeRef.current ||
      snapshot ||
      current?.audio !== "pending" ||
      !current.playback_id
    ) {
      stopOpening();
    } else {
      const id = current.playback_id;
      const session = data.session_id;
      if (player.current?.id !== id || player.current.session !== session) {
        stopOpening();
        player.current = openingPlayer(session, id, (result) =>
          send({
            type: "opening.playback",
            data: { session_id: session, playback_id: id, result },
          }),
        );
      }
    }
    if (current?.text === "failed") stopAudio();
    if (
      auto &&
      !snapshot &&
      activeRef.current &&
      ((current?.text === "pending" && current.audio === "idle") ||
        (current?.single_question && current.audio === "pending"))
    )
      void startAudio();
  }

  function startRetake(
    source: RetakeSource,
    voice: boolean,
    onStarted?: () => void,
  ) {
    enableMicOnStart.current = voice;
    onRetakeStarted.current = onStarted;
    setAudioError(null);
    send({
      type: "session.retake",
      data: {
        ...source,
        opening_mode: voice ? "voice" : "text",
        request_id: crypto.randomUUID(),
      },
    });
    practicePanel.current?.scrollIntoView({ block: "start" });
  }

  function startSession(voice: boolean) {
    setBudgetError(null);
    if (sessionStatus === "active") {
      if (
        activeRef.current &&
        opening &&
        !opening.retry_closed &&
        (opening.text === "failed" || opening.audio === "failed")
      ) {
        const stage = opening.text === "failed" ? "text" : "audio";
        enableMicOnStart.current =
          stage === "text" && voice && opening.audio === "idle";
        send({
          type: "session.start",
          data: {
            session_id: sessionRef.current,
            retry_opening: stage,
            opening_attempt: opening.attempt,
            opening_mode: voice ? "voice" : "text",
          },
        });
      } else send({ type: "session.start" });
      return;
    }
    enableMicOnStart.current = voice;
    setAudioError(null);
    send({
      type: "session.start",
      data: {
        practice_config_id: practiceConfigID,
        opening_mode: voice ? "voice" : "text",
      },
    });
  }

  async function startAudio() {
    if (!activeRef.current || audioPipeRef.current) return;
    setAudioError(null);
    const pipe = createAudioPipe(
      (data) => {
        if (activeRef.current && audioPipeRef.current === pipe)
          sendBinary(data);
      },
      () => {
        if (audioPipeRef.current === pipe) playback.current?.stop();
      },
    );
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
    if (duplex && activeRef.current && audioPipeRef.current)
      send({
        type: "audio.capture.stop",
        data: { session_id: sessionRef.current },
      });
    stopReply();
    audioPipeRef.current?.stop();
    audioPipeRef.current = null;
    setMicOn(false);
  }

  function sendChat() {
    const text = message.trim();
    if (
      text &&
      status === "open" &&
      activeRef.current &&
      openingRef.current?.text !== "failed"
    ) {
      player.current?.stop();
      clearReply();
      audioPipeRef.current?.stopPlayback();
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
    clearReply();
    stopOpening();
    stopAudio();
    endingRef.current = sessionRef.current;
    setSessionStatus("finalizing");
    setMessage("");
    requestEnd();
  }

  function requestEnd() {
    send({ type: "session.end", data: { session_id: sessionRef.current } });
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
    clearReply();
    setMode(data.playback_mode ?? "whole");
    if (!active || data.session_id !== sessionRef.current) {
      stopAudio();
      setAudioError(null);
      setMessage("");
    }
    endingRef.current = data.status === "finalizing" ? data.session_id : "";
    setFinalization(data.finalization);
    if (sessionRef.current !== data.session_id) openingRef.current = undefined;
    sessionRef.current = data.session_id;
    activeRef.current = active;

    setControl(isControl);
    setSessionStatus(data.status);
    setRetake(data.retake);
    if (data.control && data.retake) onRetakeStarted.current?.();
    onRetakeStarted.current = undefined;
    setSessionPractice(data.practice_config?.name ?? "配置未知");
    setBudgetError(null);
    setTranscript(messages);
    setEndedId(data.status === "idle" ? data.session_id : "");
    scores.update();
  }

  function onDeleted(item: Cleanup) {
    const id = item.session_id;
    if (item.scope === "session") {
      setRetake((old) => (old?.session_id === id ? undefined : old));
      setEvents((old) =>
        old.filter(
          (env) =>
            (env.data as { session_id?: string } | undefined)?.session_id !==
              id &&
            (env.data as { retake?: RetakeSource } | undefined)?.retake
              ?.session_id !== id,
        ),
      );
      setEndedId((old) => (old === id ? "" : old));
      if (sessionRef.current === id) {
        sessionRef.current = "";
        setTranscript([]);
        setFinalization(undefined);
        setOpening(undefined);
        openingRef.current = undefined;
        setSessionPractice("");
        setBudgetError(null);
        setAudioError(null);
        setEvents([]);
      }
    }
    scores.deleted(item);
  }

  // Process control and binary frames in arrival order. React may batch the
  // render, so the session and playback gates must change synchronously.
  function receiveEvent(env: Envelope) {
    if (env.type === "session.deleted") {
      onDeleted(env.data as Cleanup);
      return;
    }
    if (env.type === "hello") {
      const capabilities = env.data as
        | { reply_audio?: number; duplex?: number }
        | undefined;
      framed.current = capabilities?.reply_audio === 1;
      setDuplex(framed.current && capabilities?.duplex === 1);
      return;
    }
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
      if (data.reply && activeRef.current && framed.current) {
        replyID.current = data.reply.reply_id ?? 0;
        setReply(data.reply);
        if (data.reply.partial) {
          const turn = {
            id: ++turnIdRef.current,
            role: "assistant",
            text: data.reply.partial,
          };
          setTranscript((prev) => [...prev, turn]);
        }
      }
      applyOpening(data, true);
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
      applyOpening(data, false);
      return;
    }
    if (env.type === "audio.duck") {
      const target = env.data as {
        session_id: string;
        playback_id?: string;
        reply_id?: number;
        attempt?: number;
      };
      if (
        !duplex ||
        !activeRef.current ||
        target.session_id !== sessionRef.current
      )
        return;
      const openingPlayer = player.current;
      const replyPlayer = playback.current;
      if (openingPlayer && target.playback_id === openingPlayer.id)
        openingPlayer.duck();
      if (
        replyPlayer &&
        target.reply_id === replyPlayer.id &&
        target.attempt === replyPlayer.attempt
      )
        replyPlayer.duck();
      return;
    }
    if (env.type === "opening.audio.end") {
      const end = env.data as { session_id: string; playback_id: string };
      const playback = player.current;
      if (
        playback &&
        playback.session === end.session_id &&
        playback.id === end.playback_id
      )
        void playback.end();
      return;
    }
    const data = env.data as
      | {
          session_id?: string;
          reply_id?: number;
          text?: string;
          message?: string;
          kind?: string;
        }
      | undefined;
    if (
      env.type === "review.changed" ||
      env.type === "score.result" ||
      env.type === "score.status" ||
      (env.type === "error" &&
        (data?.kind === "scoring" ||
          data?.kind === "score_request" ||
          data?.kind === "no_answers"))
    ) {
      scores.update(
        data?.session_id,
        env.type === "error" && data?.kind !== "scoring"
          ? data?.message
          : undefined,
      );
      setEvents((prev) => [...prev, env]);
      return;
    }
    if (env.type === "error" && data?.kind === "retake") {
      enableMicOnStart.current = false;
      onRetakeStarted.current = undefined;
      setAudioError(data.message ?? "无法开始重练。");
      return;
    }
    if (data?.session_id && data.session_id !== sessionRef.current) return;
    if (
      data?.reply_id &&
      env.type !== "chat.accepted" &&
      env.type !== "asr.result" &&
      data.reply_id !== replyID.current
    )
      return;
    setEvents((prev) => [...prev, env]);
    switch (env.type) {
      case "audio.segment.end":
        playback.current?.end((env.data as ReplyState).segment_index);
        break;
      case "audio.reply.end":
      case "audio.reply.status": {
        if (!activeRef.current || !data?.reply_id) break;
        const state = env.data as ReplyState;
        setReply(state);
        if (!["sending", "sent", "waiting"].includes(state.result)) stopReply();
        break;
      }
      case "chat.accepted":
      case "asr.result": {
        clearReply();
        replyID.current = data?.reply_id ?? 0;
        if (
          activeRef.current &&
          framed.current &&
          replyID.current &&
          audioPipeRef.current
        )
          startReply(replyID.current, 1);
        setBudgetError(null);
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
          return [
            ...prev,
            { id, role: "assistant", text, reply: data?.reply_id },
          ];
        });
        break;
      }
      case "barge-in":
        clearReply();
        player.current?.stop();
        audioPipeRef.current?.stopPlayback();
        break;
      case "session.idle": {
        const idle = env.data as SessionSnapshotData;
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
        clearReply();
        stopOpening();
        openingRef.current = undefined;
        setOpening(undefined);
        setControl(false);
        stopAudio();
        setSessionStatus("idle");
        setEndedId(idle.session_id);
        scores.update(idle.session_id);
        break;
      }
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
        } else if (data?.kind === "context_budget") {
          enableMicOnStart.current = false;
          setBudgetError(data.message ?? "练习内容超出上下文预算。");
        } else if (data?.kind === "readonly") {
          setAudioError(data.message ?? "当前页面不可操作。");
        } else {
          setAudioError(data?.message ?? "请求失败，请重新检查配置。");
        }
        break;
    }
  }

  const connected = status === "open";
  const active = connected && sessionStatus === "active" && control;
  const occupied = connected && sessionStatus === "active" && !control;
  const finalizing = sessionStatus === "finalizing";
  const canAnswer = active && opening?.text !== "failed";
  const starting = active && opening?.text === "pending";
  const retryText = active && opening?.text === "failed";
  const retryAudio =
    active && opening?.audio === "failed" && !opening.retry_closed;
  const canStart =
    !finalizing &&
    connected &&
    health.isSuccess &&
    !starting &&
    (active || readiness.textReady) &&
    (sessionStatus === "active" || !!practiceConfigID);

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
          <section className="panel" ref={practicePanel}>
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
            {(sessionStatus === "active" || finalizing) && (
              <p
                className="note"
                data-testid="active-practice"
                data-session={sessionRef.current}
              >
                本场配置 · {sessionPractice}
              </p>
            )}
            {(sessionStatus === "active" || finalizing) && retake && (
              <RetakeOrigin source={retake} />
            )}
            {sessionStatus === "active" && opening?.single_question ? (
              <p className="hint">
                本场只练这一题，可分段回答。答完点「结束会话」获取独立报告。
              </p>
            ) : (
              sessionStatus === "active" && (
                <p className="hint" data-testid="playback-mode">
                  本场回复 ·{" "}
                  {mode === "sentence" && framed.current
                    ? "短句合成"
                    : "整段合成"}
                </p>
              )
            )}
            <p className="hint" aria-live="polite">
              {!connected || !health.isSuccess
                ? "等待连接 Core…"
                : finalizing
                  ? "已停止录音和播报，收尾完成后即可开始下一场。"
                  : occupied
                    ? "已有控制页正在进行会话，当前页面仅可查看历史；控制页断开后可再次点击「开始会话」继续本场。"
                    : retryText
                      ? "请重试开场或结束本场。"
                      : active
                        ? opening?.single_question
                          ? micOn
                            ? "麦克风已开启，可继续补充回答。"
                            : "请用文字作答，或在语音检查通过后开启麦克风。"
                          : micOn
                            ? "麦克风已开启，可随时打断面试官。"
                            : "可以输入文字，关闭麦克风时仅接收文字回复。"
                        : !practiceConfigID
                          ? "请先加载并选择练习配置。"
                          : !readiness.textReady
                            ? "先配置并检查对话生成，再开始会话。"
                            : readiness.voiceReady
                              ? "开始后将自动开麦并播报首题，也可仅用文字。"
                              : "可以开始文字练习，语音还需完成其余检查。"}
            </p>
            <div aria-live="polite">
              <FinalizationNotice
                info={finalization}
                waiting={finalizing}
                retry={connected ? requestEnd : undefined}
              />
            </div>
            {sessionStatus === "active" && opening && (
              <p
                data-testid="opening"
                aria-live="polite"
                className={opening.message ? "error" : "note"}
              >
                {openingLabel(opening)}
              </p>
            )}
            <div className="actions">
              <button
                type="button"
                className="primary"
                onClick={() => startSession(readiness.voiceReady)}
                disabled={!canStart}
              >
                {starting
                  ? "开场中"
                  : retryText
                    ? "重试开场"
                    : retryAudio
                      ? "重试播报"
                      : "开始会话"}
              </button>
              {sessionStatus === "idle" && readiness.voiceReady && (
                <button
                  type="button"
                  disabled={!canStart}
                  onClick={() => startSession(false)}
                >
                  仅文字开始
                </button>
              )}
              <button type="button" onClick={endSession} disabled={!active}>
                结束会话
              </button>
              <button
                type="button"
                onClick={micOn ? stopAudio : startAudio}
                disabled={!micOn && (!canAnswer || !readiness.voiceReady)}
              >
                {micOn ? "关闭麦克风" : "开启麦克风"}
              </button>
            </div>
            {connected && (
              <p className="hint" data-testid="duplex-mode">
                起音保护与短句限量 · {duplex ? "已开启" : "已关闭"}
              </p>
            )}
            <p className="note" data-testid="barge-in">
              起音通知 · {bargeInCount > 0 ? `已触发 ${bargeInCount} 次` : "无"}
            </p>
            {budgetError ? (
              <p className="error" role="alert" data-testid="context-error">
                {budgetError}
              </p>
            ) : null}
            {audioError ? (
              <p className="error" data-testid="audio-error">
                {audioError}
              </p>
            ) : null}

            {active && reply && replyLabel(reply) && (
              <div
                className="note"
                aria-live="polite"
                data-testid="reply-playback"
              >
                <span>{replyLabel(reply)}</span>
                {reply.result === "resumable" && reply.resume_from && (
                  <button type="button" onClick={resumeAudio}>
                    从未播放段继续
                  </button>
                )}
              </div>
            )}

            <div className="chat-entry">
              <input
                type="text"
                value={message}
                placeholder="输入消息…"
                disabled={!canAnswer}
                onChange={(e) => setMessage(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.nativeEvent.isComposing)
                    sendChat();
                }}
              />
              <button type="button" onClick={sendChat} disabled={!canAnswer}>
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
          <ScorePanel
            retake={{
              busy: sessionStatus !== "idle",
              textReady: connected && health.isSuccess && readiness.textReady,
              voiceReady: connected && readiness.voiceReady,
              start: startRetake,
            }}
            onDeleted={onDeleted}
            audioBusy={
              micOn ||
              occupied ||
              opening?.audio === "pending" ||
              (!!reply && ["sending", "sent", "waiting"].includes(reply.result))
            }
            endedId={endedId}
            connected={connected}
            send={send}
            requestError={scores.requestError}
          />
          <details className="panel">
            <summary>事件流</summary>
            <pre data-testid="events">
              {events.length === 0
                ? "暂无事件"
                : events.map((env) => JSON.stringify(env)).join("\n")}
            </pre>
          </details>
        </div>
        <ConfigPanel onSelectionChange={setPracticeConfigID} />
      </div>
    </main>
  );
}
