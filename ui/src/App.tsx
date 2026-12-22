import { useQuery } from "@tanstack/react-query";
import { useMemo, useRef, useState } from "react";
import { type AudioPipe, createAudioPipe } from "./audio";
import { useTransport } from "./transport";

async function fetchHealth(): Promise<string> {
  const res = await fetch("/healthz");
  if (!res.ok) {
    throw new Error(`health check failed: ${res.status}`);
  }
  return res.text();
}

export default function App() {
  const health = useQuery({
    queryKey: ["health"],
    queryFn: fetchHealth,
    refetchInterval: 3000,
  });
  const audioPipeRef = useRef<AudioPipe | null>(null);
  const sendBinaryRef = useRef<(data: ArrayBuffer) => void>(() => {});
  const [message, setMessage] = useState("");

  const { status, events, send, sendBinary } = useTransport((data) => {
    audioPipeRef.current?.play(data);
  });
  sendBinaryRef.current = sendBinary;

  function getAudioPipe(): AudioPipe {
    if (!audioPipeRef.current) {
      audioPipeRef.current = createAudioPipe((data) =>
        sendBinaryRef.current(data),
      );
    }
    return audioPipeRef.current;
  }

  async function startAudio() {
    await getAudioPipe().start();
  }

  function stopAudio() {
    audioPipeRef.current?.stop();
  }

  function sendChat() {
    const text = message.trim();
    if (text) {
      send({ type: "chat.send", data: { text } });
      setMessage("");
    }
  }

  const assistantText = useMemo(() => {
    let text = "";
    for (const env of events) {
      if (env.type === "llm.delta") {
        const data = env.data as { text?: string } | undefined;
        text += data?.text ?? "";
      }
    }
    return text;
  }, [events]);

  const bargeInCount = useMemo(
    () => events.filter((env) => env.type === "barge-in").length,
    [events],
  );

  return (
    <main className="container">
      <h1>AI 面试机</h1>
      <p>Core 进程状态</p>
      <pre data-testid="health">
        {health.isSuccess
          ? `在线：${health.data}`
          : health.isError
            ? `离线：${String(health.error)}`
            : "检测中…"}
      </pre>

      <h2>双工通道</h2>
      <p>连接状态：{status}</p>
      <button type="button" onClick={() => send({ type: "session.start" })}>
        开始会话
      </button>
      <button type="button" onClick={() => send({ type: "session.end" })}>
        结束会话
      </button>

      <h2>音频管线</h2>
      <button type="button" onClick={startAudio}>
        开启麦克风
      </button>
      <button type="button" onClick={stopAudio}>
        关闭麦克风
      </button>
      <p data-testid="barge-in">
        打断触发：{bargeInCount > 0 ? `已触发 ${bargeInCount} 次` : "无"}
      </p>

      <h2>对话</h2>
      <input
        type="text"
        value={message}
        placeholder="输入消息…"
        onChange={(e) => setMessage(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter") sendChat();
        }}
      />
      <button type="button" onClick={sendChat}>
        发送
      </button>
      <pre data-testid="assistant">{assistantText || "（等待响应…）"}</pre>

      <h2>事件流</h2>
      <pre data-testid="events">
        {events.length === 0
          ? "暂无事件"
          : events.map((env) => JSON.stringify(env)).join("\n")}
      </pre>
    </main>
  );
}
