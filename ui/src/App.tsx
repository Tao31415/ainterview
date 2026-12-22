import { useQuery } from "@tanstack/react-query";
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
  const { status, events, send } = useTransport();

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

      <h2>事件流</h2>
      <pre data-testid="events">
        {events.length === 0
          ? "暂无事件"
          : events.map((env) => JSON.stringify(env)).join("\n")}
      </pre>
    </main>
  );
}
