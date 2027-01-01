import { useEffect, useRef, useState } from "react";
import { preferredAudioFormat } from "./audio";

export type FrameType =
  | "session.deleted"
  | "review.changed"
  | "reply.displayed"
  | "provider.check"
  | "provider.result"
  | "session.start"
  | "session.retake"
  | "session.end"
  | "opening.audio.end"
  | "opening.playback"
  | "audio.capture.stop"
  | "audio.duck"
  | "audio.progress"
  | "audio.segment.end"
  | "audio.reply.end"
  | "audio.reply.status"
  | "audio.playback"
  | "audio.resume"
  | "chat.send"
  | "chat.accepted"
  | "score.retry"
  | "score.status"
  | "score.rerun"
  | "hello"
  | "session.status"
  | "session.idle"
  | "session.snapshot"
  | "llm.delta"
  | "llm.done"
  | "asr.result"
  | "score.result"
  | "barge-in"
  | "error";

export interface Envelope {
  type: FrameType;
  data?: unknown;
}

export interface Finalization {
  deadline_at: number;
  total: number;
  pending: number;
  missing?: {
    before_end?: boolean;
    position: number;
    reason:
      | "timeout"
      | "restart"
      | "recognition_failed"
      | "empty_transcript"
      | "disconnected";
  }[];
  save_failed?: boolean;
}

export interface RetakeSource {
  session_id: string;
  report_version: number;
  question_id: string;
}

export interface Opening {
  single_question?: boolean;
  text: "pending" | "ready" | "failed" | "skipped";
  audio: "idle" | "pending" | "ready" | "failed" | "skipped";
  attempt: number;
  retry_closed?: boolean;
  question?: string;
  message?: string;
  playback_id?: string;
}

export interface ReplyState {
  session_id: string;
  reply_id: number;
  segment_index: number;
  confirmed: number;
  attempt: number;
  resume_from?: number;
  fallback?: boolean;
  partial?: string;
  result:
    | "sending"
    | "sent"
    | "ready"
    | "waiting"
    | "resumable"
    | "failed"
    | "unknown"
    | "incomplete"
    | "disconnected"
    | "restart";
}

export interface SessionStatusData {
  retake?: RetakeSource;
  playback_mode?: "whole" | "sentence";
  opening?: Opening;
  finalization?: Finalization;
  practice_config?: PracticeConfig;
  session_id: string;
  status: string;
  control: boolean;
}

export interface PracticeConfig {
  id: string;
  name: string;
  persona: string;
  rubric: { name: string; weight: number; criteria: string }[];
  question_bank: string[];
  created_at: string;
  updated_at: string;
}

export interface ErrorData {
  message: string;
}

export interface SnapshotMessage {
  role: string;
  text: string;
}

export interface SessionSnapshotData extends SessionStatusData {
  reply?: ReplyState;
  messages: SnapshotMessage[];
}

export type ConnectionStatus =
  | "connecting"
  | "open"
  | "reconnecting"
  | "closed";

const MAX_RETRY_DELAY_MS = 10000;

function wsUrl(): string {
  const protocol = window.location.protocol === "https:" ? "wss" : "ws";
  const url = new URL(`${protocol}://${window.location.host}/ws`);
  url.searchParams.set("reply_audio", "1");
  if (new URLSearchParams(window.location.search).get("duplex") !== "0")
    url.searchParams.set("duplex", "1");
  if (preferredAudioFormat() === "pcm") {
    url.searchParams.set("audio", "pcm");
  }
  return url.toString();
}

interface TransportHandlers {
  onEvent: (env: Envelope) => void;
  onBinary: (data: ArrayBuffer) => void;
  onDisconnect: () => void;
}

export function useTransport(handlers: TransportHandlers) {
  const [status, setStatus] = useState<ConnectionStatus>("connecting");
  const socketRef = useRef<WebSocket | null>(null);
  const handlersRef = useRef(handlers);
  handlersRef.current = handlers;

  useEffect(() => {
    let disposed = false;
    let retry = 0;
    let retryTimer: number | null = null;

    function connect() {
      if (disposed) {
        return;
      }
      const socket = new WebSocket(wsUrl());
      // Deliver PCM/Opus synchronously in wire order. A FileReader callback
      // for A could otherwise finish after B's session.status or a barge-in.
      socket.binaryType = "arraybuffer";
      socketRef.current = socket;
      setStatus(retry === 0 ? "connecting" : "reconnecting");

      socket.addEventListener("open", () => {
        if (disposed || socketRef.current !== socket) {
          return;
        }
        retry = 0;
        setStatus("open");
      });
      socket.addEventListener("message", (event: MessageEvent) => {
        if (disposed || socketRef.current !== socket) return;
        if (event.data instanceof ArrayBuffer) {
          handlersRef.current.onBinary(event.data);
          return;
        }
        let env: Envelope;
        try {
          env = JSON.parse(String(event.data));
        } catch {
          return;
        }
        handlersRef.current.onEvent(env);
      });
      socket.addEventListener("close", () => {
        if (disposed || socketRef.current !== socket) {
          return;
        }
        socketRef.current = null;
        handlersRef.current.onDisconnect();
        setStatus("reconnecting");
        const delay = Math.min(1000 * 2 ** retry, MAX_RETRY_DELAY_MS);
        retry += 1;
        retryTimer = window.setTimeout(connect, delay);
      });
    }

    // React StrictMode disposes the first effect before this microtask.
    queueMicrotask(connect);

    return () => {
      disposed = true;
      if (retryTimer !== null) {
        window.clearTimeout(retryTimer);
      }
      socketRef.current?.close();
      socketRef.current = null;
    };
  }, []);

  const send = (env: Envelope) => {
    if (socketRef.current?.readyState === WebSocket.OPEN) {
      socketRef.current.send(JSON.stringify(env));
    }
  };

  const sendBinary = (data: ArrayBuffer) => {
    if (socketRef.current?.readyState === WebSocket.OPEN) {
      socketRef.current.send(data);
    }
  };

  return { status, send, sendBinary };
}
