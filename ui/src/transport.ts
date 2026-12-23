import { useEffect, useRef, useState } from "react";

export type FrameType =
  | "session.start"
  | "session.end"
  | "chat.send"
  | "score.rerun"
  | "hello"
  | "session.status"
  | "session.idle"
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

export type ConnectionStatus = "connecting" | "open" | "closed";

function wsUrl(): string {
  const protocol = window.location.protocol === "https:" ? "wss" : "ws";
  return `${protocol}://${window.location.host}/ws`;
}

export function useTransport(onBinary?: (data: ArrayBuffer) => void) {
  const [status, setStatus] = useState<ConnectionStatus>("connecting");
  const [events, setEvents] = useState<Envelope[]>([]);
  const socketRef = useRef<WebSocket | null>(null);
  const onBinaryRef = useRef(onBinary);
  onBinaryRef.current = onBinary;

  useEffect(() => {
    const socket = new WebSocket(wsUrl());
    socketRef.current = socket;

    socket.addEventListener("open", () => setStatus("open"));
    socket.addEventListener("close", () => setStatus("closed"));
    socket.addEventListener("error", () => setStatus("closed"));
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

    return () => {
      socket.close();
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
