import { useEffect, useRef, useState } from "react";
import { preferredAudioFormat } from "./audio";

export type FrameType =
  | "session.start"
  | "session.end"
  | "chat.send"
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

export interface SessionStatusData {
  status: string;
}

export interface ErrorData {
  message: string;
}

export interface SnapshotMessage {
  role: string;
  text: string;
}

export interface SessionSnapshotData {
  status: string;
  session_id: string;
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
  if (preferredAudioFormat() === "pcm") {
    url.searchParams.set("audio", "pcm");
  }
  return url.toString();
}

export function useTransport(onBinary?: (data: ArrayBuffer) => void) {
  const [status, setStatus] = useState<ConnectionStatus>("connecting");
  const [events, setEvents] = useState<Envelope[]>([]);
  const socketRef = useRef<WebSocket | null>(null);
  const onBinaryRef = useRef(onBinary);
  onBinaryRef.current = onBinary;

  useEffect(() => {
    let disposed = false;
    let retry = 0;
    let retryTimer: number | null = null;
    let socket: WebSocket | null = null;

    function connect() {
      if (disposed) {
        return;
      }
      socket = new WebSocket(wsUrl());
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
        if (event.data instanceof Blob) {
          const reader = new FileReader();
          reader.onload = () =>
            onBinaryRef.current?.(reader.result as ArrayBuffer);
          reader.readAsArrayBuffer(event.data);
          return;
        }
        try {
          const env: Envelope = JSON.parse(String(event.data));
          setEvents((prev) => [...prev, env]);
        } catch {
          // Ignore non-JSON text frames.
        }
      });
      socket.addEventListener("close", () => {
        if (disposed || socketRef.current !== socket) {
          return;
        }
        socketRef.current = null;
        setStatus("reconnecting");
        const delay = Math.min(1000 * 2 ** retry, MAX_RETRY_DELAY_MS);
        retry += 1;
        retryTimer = window.setTimeout(connect, delay);
      });
    }

    connect();

    return () => {
      disposed = true;
      if (retryTimer !== null) {
        window.clearTimeout(retryTimer);
      }
      socket?.close();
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

  return { status, events, send, sendBinary };
}
