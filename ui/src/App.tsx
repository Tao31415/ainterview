import { useQuery } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { type AudioPipe, createAudioPipe } from "./audio";
import { type SessionSnapshotData, useTransport } from "./transport";

interface RubricDimension {
  name: string;
  weight: number;
  criteria: string;
}

interface ProviderConfig {
  provider: string;
  base_url: string;
  model: string;
  api_key_set: boolean;
}

interface TTSConfig extends ProviderConfig {
  voice: string;
  format: string;
  sample_rate: number;
}

interface VADConfig {
  threshold: number;
  silence_ms: number;
  sample_rate: number;
}

interface AppConfig {
  llm: ProviderConfig;
  asr: ProviderConfig;
  tts: TTSConfig;
  vad: VADConfig;
  interview: {
    persona: string;
    rubric: RubricDimension[];
    question_bank: string[];
  };
}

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
  session_id: string;
  messages: SessionMessage[];
  score: ScoreResult | null;
}

async function fetchHealth(): Promise<string> {
  const res = await fetch("/healthz");
  if (!res.ok) {
    throw new Error(`health check failed: ${res.status}`);
  }
  return res.text();
}

async function fetchConfig(): Promise<AppConfig> {
  const res = await fetch("/config");
  if (!res.ok) {
    throw new Error(`config fetch failed: ${res.status}`);
  }
  return res.json();
}

async function fetchScore(): Promise<ScoreResult | null> {
  const res = await fetch("/score");
  if (res.status === 404) {
    return null;
  }
  if (!res.ok) {
    throw new Error(`score fetch failed: ${res.status}`);
  }
  return res.json();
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
    refetchInterval: 3000,
  });
  const audioPipeRef = useRef<AudioPipe | null>(null);
  const sendBinaryRef = useRef<(data: ArrayBuffer) => void>(() => {});
  const [message, setMessage] = useState("");
  const [audioError, setAudioError] = useState<string | null>(null);
  const [transcript, setTranscript] = useState<Turn[]>([]);
  const [score, setScore] = useState<ScoreResult | null | undefined>(undefined);
  const [scoring, setScoring] = useState(false);
  const [scoreError, setScoreError] = useState<string | null>(null);
  const [hasEndedSession, setHasEndedSession] = useState(false);
  const [sessionStatus, setSessionStatus] = useState("idle");
  const [history, setHistory] = useState<SessionSummary[]>([]);
  const [historyError, setHistoryError] = useState<string | null>(null);
  const [selectedSession, setSelectedSession] = useState<SessionDetail | null>(
    null,
  );
  const processedRef = useRef(0);
  const turnIdRef = useRef(0);
  const scoringRef = useRef(false);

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
    try {
      setAudioError(null);
      await getAudioPipe().start();
    } catch (err) {
      setAudioError(err instanceof Error ? err.message : String(err));
    }
  }

  function stopAudio() {
    audioPipeRef.current?.stop();
  }

  function sendChat() {
    const text = message.trim();
    if (text && status === "open") {
      send({ type: "chat.send", data: { text } });
      setMessage("");
      setTranscript((prev) => [
        ...prev,
        { id: ++turnIdRef.current, role: "user", text },
      ]);
    }
  }

  function startSession() {
    setTranscript([]);
    processedRef.current = events.length;
    send({ type: "session.start" });
  }

  function rerunScore() {
    if (status !== "open" || scoring) {
      return;
    }
    setScoreError(null);
    scoringRef.current = true;
    setScoring(true);
    send({ type: "score.rerun" });
  }

  const reloadHistory = useCallback(async () => {
    try {
      setHistory(await fetchSessions());
      setHistoryError(null);
    } catch (err) {
      setHistoryError(err instanceof Error ? err.message : String(err));
    }
  }, []);

  async function openSession(sessionID: string) {
    try {
      setHistoryError(null);
      setSelectedSession(await fetchSessionDetail(sessionID));
    } catch (err) {
      setHistoryError(err instanceof Error ? err.message : String(err));
    }
  }

  const bargeInCount = useMemo(
    () => events.filter((env) => env.type === "barge-in").length,
    [events],
  );

  const config = useQuery({
    queryKey: ["config"],
    queryFn: fetchConfig,
  });

  useEffect(() => {
    let cancelled = false;
    fetchScore()
      .then((data) => {
        if (cancelled) {
          return;
        }
        setScore(data);
        if (data) {
          setHasEndedSession(true);
        }
      })
      .catch((err) => {
        if (!cancelled) {
          setScoreError(err instanceof Error ? err.message : String(err));
        }
      });
    reloadHistory();
    return () => {
      cancelled = true;
    };
  }, [reloadHistory]);

  useEffect(() => {
    for (let i = processedRef.current; i < events.length; i++) {
      const env = events[i];
      if (env.type === "session.snapshot") {
        const data = env.data as SessionSnapshotData | undefined;
        if (data) {
          setTranscript(
            data.messages.map((message) => ({
              id: ++turnIdRef.current,
              role: message.role,
              text: message.text,
            })),
          );
          setSessionStatus(data.status);
          if (data.status === "idle" && data.session_id !== "") {
            setHasEndedSession(true);
          }
          scoringRef.current = false;
          setScoring(false);
          setScoreError(null);
          fetchScore()
            .then((latest) => {
              setScore(latest);
              if (latest) {
                setHasEndedSession(true);
              }
            })
            .catch((err) => {
              setScoreError(err instanceof Error ? err.message : String(err));
            });
          reloadHistory();
        }
      } else if (env.type === "session.status") {
        const data = env.data as { status?: string } | undefined;
        if (data?.status) {
          setSessionStatus(data.status);
        }
      } else if (env.type === "asr.result") {
        const text = (env.data as { text?: string } | undefined)?.text ?? "";
        if (text) {
          setTranscript((prev) => [
            ...prev,
            { id: ++turnIdRef.current, role: "user", text },
          ]);
        }
      } else if (env.type === "llm.delta") {
        const text = (env.data as { text?: string } | undefined)?.text ?? "";
        setTranscript((prev) => {
          const next = [...prev];
          const last = next[next.length - 1];
          if (last && last.role === "assistant") {
            next[next.length - 1] = { ...last, text: last.text + text };
          } else {
            next.push({
              id: ++turnIdRef.current,
              role: "assistant",
              text,
            });
          }
          return next;
        });
      } else if (env.type === "barge-in") {
        audioPipeRef.current?.stopPlayback();
      } else if (env.type === "score.result") {
        const data = env.data as ScoreResult | undefined;
        if (data) {
          setScore(data);
          setHasEndedSession(true);
          scoringRef.current = false;
          setScoring(false);
          setScoreError(null);
          reloadHistory();
        }
      } else if (env.type === "session.idle") {
        setSessionStatus("idle");
        setHasEndedSession(true);
        scoringRef.current = true;
        setScoring(true);
        setScoreError(null);
      } else if (env.type === "error" && scoringRef.current) {
        const message =
          (env.data as { message?: string } | undefined)?.message ?? "评分失败";
        setScoreError(message);
        scoringRef.current = false;
        setScoring(false);
      }
      processedRef.current = i + 1;
    }
  }, [events, reloadHistory]);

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
      <p>
        连接状态：
        {status === "open"
          ? "已连接"
          : status === "connecting"
            ? "连接中…"
            : status === "reconnecting"
              ? "重连中…"
              : "已断开"}
      </p>
      <p>会话状态：{sessionStatus === "active" ? "进行中" : "空闲"}</p>
      <button type="button" onClick={startSession} disabled={status !== "open"}>
        开始会话
      </button>
      <button
        type="button"
        onClick={() => send({ type: "session.end" })}
        disabled={status !== "open"}
      >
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
      {audioError ? (
        <p className="error" data-testid="audio-error">
          {audioError}
        </p>
      ) : null}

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
      <button type="button" onClick={sendChat} disabled={status !== "open"}>
        发送
      </button>

      <h2>转录</h2>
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
          <p data-testid="score-empty">暂无评分</p>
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
          disabled={status !== "open" || scoring || !hasEndedSession}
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
                  onClick={() => openSession(item.session_id)}
                >
                  {new Date(item.ended_at).toLocaleString()} ·{" "}
                  {item.scored ? `总分 ${item.overall.toFixed(1)}` : "未评分"}
                </button>
              </li>
            ))}
          </ul>
        )}
        {selectedSession ? (
          <div className="history-detail" data-testid="history-detail">
            <h4>历史会话 {selectedSession.session_id}</h4>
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
            <button type="button" onClick={() => setSelectedSession(null)}>
              关闭
            </button>
          </div>
        ) : null}
      </div>

      <h2>配置</h2>
      <ConfigPanel
        config={config.data}
        error={config.isError ? String(config.error) : undefined}
      />

      <h2>事件流</h2>
      <pre data-testid="events">
        {events.length === 0
          ? "暂无事件"
          : events.map((env) => JSON.stringify(env)).join("\n")}
      </pre>
    </main>
  );
}

function ConfigPanel({
  config,
  error,
}: {
  config?: AppConfig;
  error?: string;
}) {
  if (error) {
    return <p>配置加载失败：{error}</p>;
  }
  if (!config) {
    return <p>配置加载中…</p>;
  }
  return (
    <div className="config" data-testid="config">
      <h3>LLM</h3>
      <label>
        Provider
        <input defaultValue={config.llm.provider} readOnly />
      </label>
      <label>
        Base URL
        <input defaultValue={config.llm.base_url} readOnly />
      </label>
      <label>
        Model
        <input defaultValue={config.llm.model} readOnly />
      </label>
      <label>
        API Key
        <input
          defaultValue={config.llm.api_key_set ? "已配置" : "未配置"}
          readOnly
        />
      </label>

      <h3>ASR</h3>
      <label>
        Provider
        <input defaultValue={config.asr.provider} readOnly />
      </label>
      <label>
        Base URL
        <input defaultValue={config.asr.base_url} readOnly />
      </label>
      <label>
        Model
        <input defaultValue={config.asr.model} readOnly />
      </label>
      <label>
        API Key
        <input
          defaultValue={config.asr.api_key_set ? "已配置" : "未配置"}
          readOnly
        />
      </label>

      <h3>TTS</h3>
      <label>
        Provider
        <input defaultValue={config.tts.provider} readOnly />
      </label>
      <label>
        Base URL
        <input defaultValue={config.tts.base_url} readOnly />
      </label>
      <label>
        Model
        <input defaultValue={config.tts.model} readOnly />
      </label>
      <label>
        Voice
        <input defaultValue={config.tts.voice} readOnly />
      </label>
      <label>
        Format
        <input defaultValue={config.tts.format} readOnly />
      </label>
      <label>
        Sample Rate
        <input defaultValue={String(config.tts.sample_rate)} readOnly />
      </label>
      <label>
        API Key
        <input
          defaultValue={config.tts.api_key_set ? "已配置" : "未配置"}
          readOnly
        />
      </label>

      <h3>VAD</h3>
      <label>
        Threshold
        <input defaultValue={String(config.vad.threshold)} readOnly />
      </label>
      <label>
        Silence (ms)
        <input defaultValue={String(config.vad.silence_ms)} readOnly />
      </label>
      <label>
        Sample Rate
        <input defaultValue={String(config.vad.sample_rate)} readOnly />
      </label>

      <p className="note">
        配置由 Core 启动时从 YAML / 环境变量加载，修改后需重启 Core 生效。
      </p>

      <h3>面试约束</h3>
      <label>
        Persona
        <textarea defaultValue={config.interview.persona} readOnly rows={2} />
      </label>
      <h4>评分维度（rubric）</h4>
      {config.interview.rubric.map((d) => (
        <div key={d.name} className="rubric-row">
          <span>
            {d.name}（权重 {d.weight}）
          </span>
          <span>{d.criteria}</span>
        </div>
      ))}
      <h4>题目库</h4>
      <ul>
        {config.interview.question_bank.map((q) => (
          <li key={q}>{q}</li>
        ))}
      </ul>
    </div>
  );
}
