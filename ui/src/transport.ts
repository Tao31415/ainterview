import { useEffect, useRef, useState } from "react";

export type FrameType =
  | "session.start"
  | "session.end"
  | "hello"
  | "session.status"
  | "session.idle"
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

export function useTransport() {
  const [status, setStatus] = useState<ConnectionStatus>("connecting");
  const [events, setEvents] = useState<Envelope[]>([]);
  const socketRef = useRef<WebSocket | null>(null);

  useEffect(() => {
    const socket = new WebSocket(wsUrl());
    socketRef.current = socket;

    socket.addEventListener("open", () => setStatus("open"));
    socket.addEventListener("close", () => setStatus("closed"));
    socket.addEventListener("error", () => setStatus("closed"));
    socket.addEventListener("message", (event: MessageEvent) => {
      try {
        const env: Envelope = JSON.parse(String(event.data));
        setEvents((prev) => [...prev, env]);
      } catch {
        // Ignore non-JSON frames for now.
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

  return { status, events, send };
}
