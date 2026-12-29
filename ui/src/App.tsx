import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { type AudioPipe, createAudioPipe, preferredAudioFormat } from "./audio";
import {
  type Envelope,
  type SessionSnapshotData,
  type SessionStatusData,
  useTransport,
} from "./transport";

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

interface ProviderDraft {
  provider: string;
  base_url: string;
  model: string;
  api_key: string;
}

interface TTSDraft extends ProviderDraft {
  voice: string;
  format: string;
  sample_rate: number;
}

interface VADDraft {
  threshold: number;
  silence_ms: number;
  sample_rate: number;
}

interface RubricDraft {
  id: string;
  name: string;
  weight: number;
  criteria: string;
}

interface InterviewDraft {
  persona: string;
  rubric: RubricDraft[];
  question_bank: string;
}

interface ConfigDraft {
  llm: ProviderDraft;
  asr: ProviderDraft;
  tts: TTSDraft;
  vad: VADDraft;
  interview: InterviewDraft;
}

function toConfigDraft(config: AppConfig): ConfigDraft {
  return {
    llm: {
      provider: config.llm.provider,
      base_url: config.llm.base_url,
      model: config.llm.model,
      api_key: "",
    },
    asr: {
      provider: config.asr.provider,
      base_url: config.asr.base_url,
      model: config.asr.model,
      api_key: "",
    },
    tts: {
      provider: config.tts.provider,
      base_url: config.tts.base_url,
      model: config.tts.model,
      api_key: "",
      voice: config.tts.voice,
      format: config.tts.format,
      sample_rate: config.tts.sample_rate,
    },
    vad: {
      threshold: config.vad.threshold,
      silence_ms: config.vad.silence_ms,
      sample_rate: config.vad.sample_rate,
    },
    interview: {
      persona: config.interview.persona,
      rubric: config.interview.rubric.map((dimension) => ({
        id: crypto.randomUUID(),
        name: dimension.name,
        weight: dimension.weight,
        criteria: dimension.criteria,
      })),
      question_bank: config.interview.question_bank.join("\n"),
    },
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
  const [micOn, setMicOn] = useState(false);
  const [events, setEvents] = useState<Envelope[]>([]);
  const sessionRef = useRef("");
  const activeRef = useRef(false);
  const scoreRequest = useRef(0);
  const [message, setMessage] = useState("");
  const [audioError, setAudioError] = useState<string | null>(null);
  const [transcript, setTranscript] = useState<Turn[]>([]);
  const [score, setScore] = useState<ScoreResult | null | undefined>(undefined);
  const [scoring, setScoring] = useState(false);
  const [scoreError, setScoreError] = useState<string | null>(null);
  const [hasEndedSession, setHasEndedSession] = useState(false);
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
      activeRef.current = false;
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
      setAudioError(err instanceof Error ? err.message : String(err));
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
      send({ type: "chat.send", data: { text } });
      setMessage("");
    }
  }

  function endSession() {
    if (!activeRef.current) return;
    activeRef.current = false;
    stopAudio();
    send({ type: "session.end" });
  }

  function beginScoring() {
    scoreRequest.current++;
    setScoreError(null);
    scoringRef.current = true;
    setScoring(true);
  }

  function rerunScore() {
    if (status !== "open" || scoring || activeRef.current) return;
    beginScoring();
    send({ type: "score.rerun" });
  }

  const bargeInCount = useMemo(
    () => events.filter((env) => env.type === "barge-in").length,
    [events],
  );

  const config = useQuery({
    queryKey: ["config"],
    queryFn: fetchConfig,
  });

  function restoreSession(data: SessionStatusData, messages: Turn[]) {
    const active = data.status === "active";
    if (!active || data.session_id !== sessionRef.current) {
      stopAudio();
      setAudioError(null);
      setMessage("");
      setSelectedId("");
    }
    sessionRef.current = data.session_id;
    activeRef.current = active;
    setSessionStatus(data.status);
    setTranscript(messages);
    const ended = !active && data.session_id !== "";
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
    if (env.type === "session.snapshot") {
      const data = env.data as SessionSnapshotData;
      restoreSession(
        data,
        data.messages.map(({ role, text }) => ({
          id: ++turnIdRef.current,
          role,
          text,
        })),
      );
      setEvents([env]);
      return;
    }
    if (env.type === "session.status") {
      const data = env.data as SessionStatusData;
      if (data.session_id !== sessionRef.current) {
        restoreSession(data, []);
        setEvents([env]);
      }
      return;
    }
    const data = env.data as
      | { session_id?: string; text?: string; message?: string }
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
      case "session.idle":
        activeRef.current = false;
        stopAudio();
        setSessionStatus("idle");
        setHasEndedSession(true);
        beginScoring();
        void historyQuery.refetch();
        break;
      case "score.result":
        scoreRequest.current++;
        setScore(env.data as ScoreResult);
        scoringRef.current = false;
        setScoring(false);
        setScoreError(null);
        break;
      case "error":
        if (scoringRef.current) {
          setScoreError(data?.message ?? "评分失败");
          scoringRef.current = false;
          setScoring(false);
        }
        break;
    }
  }

  const active = status === "open" && sessionStatus === "active";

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
      <button
        type="button"
        onClick={() => send({ type: "session.start" })}
        disabled={status !== "open" || active}
      >
        开始会话
      </button>
      <button type="button" onClick={endSession} disabled={!active}>
        结束会话
      </button>

      <h2>音频管线</h2>
      <p data-testid="audio-format">
        音频编码：
        {preferredAudioFormat() === "pcm"
          ? "PCM 48kHz 回退"
          : "Opus 48kHz（WebCodecs）"}
      </p>
      <button type="button" onClick={startAudio} disabled={!active || micOn}>
        开启麦克风
      </button>
      <button type="button" onClick={stopAudio} disabled={!micOn}>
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
        disabled={!active}
        onChange={(e) => setMessage(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter") sendChat();
        }}
      />
      <button type="button" onClick={sendChat} disabled={!active}>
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
                  onClick={() => setSelectedId(item.session_id)}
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
            <button type="button" onClick={() => setSelectedId("")}>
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
  const [draft, setDraft] = useState<ConfigDraft | null>(null);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);

  useEffect(() => {
    if (config) {
      setDraft(toConfigDraft(config));
    }
  }, [config]);

  if (error) {
    return <p>配置加载失败：{error}</p>;
  }
  if (!config || !draft) {
    return <p>配置加载中…</p>;
  }

  function updateProvider(
    section: "llm" | "asr",
    patch: Partial<ProviderDraft>,
  ) {
    setDraft((prev) => {
      if (!prev) {
        return prev;
      }
      if (section === "llm") {
        return { ...prev, llm: { ...prev.llm, ...patch } };
      }
      return { ...prev, asr: { ...prev.asr, ...patch } };
    });
  }

  function updateTTS(patch: Partial<TTSDraft>) {
    setDraft((prev) =>
      prev ? { ...prev, tts: { ...prev.tts, ...patch } } : prev,
    );
  }

  function updateVAD(patch: Partial<VADDraft>) {
    setDraft((prev) =>
      prev ? { ...prev, vad: { ...prev.vad, ...patch } } : prev,
    );
  }

  function updateInterview(patch: Partial<InterviewDraft>) {
    setDraft((prev) =>
      prev ? { ...prev, interview: { ...prev.interview, ...patch } } : prev,
    );
  }

  function updateRubric(id: string, patch: Partial<RubricDraft>) {
    setDraft((prev) =>
      prev
        ? {
            ...prev,
            interview: {
              ...prev.interview,
              rubric: prev.interview.rubric.map((dimension) =>
                dimension.id === id ? { ...dimension, ...patch } : dimension,
              ),
            },
          }
        : prev,
    );
  }

  function addRubric() {
    setDraft((prev) =>
      prev
        ? {
            ...prev,
            interview: {
              ...prev.interview,
              rubric: [
                ...prev.interview.rubric,
                {
                  id: crypto.randomUUID(),
                  name: "",
                  weight: 0.1,
                  criteria: "",
                },
              ],
            },
          }
        : prev,
    );
  }

  function removeRubric(id: string) {
    setDraft((prev) =>
      prev
        ? {
            ...prev,
            interview: {
              ...prev.interview,
              rubric: prev.interview.rubric.filter(
                (dimension) => dimension.id !== id,
              ),
            },
          }
        : prev,
    );
  }

  async function saveConfig() {
    if (!draft) {
      return;
    }
    setSaving(true);
    setSaveError(null);
    const payload = {
      llm: draft.llm,
      asr: draft.asr,
      tts: draft.tts,
      vad: draft.vad,
      interview: {
        persona: draft.interview.persona,
        rubric: draft.interview.rubric.map(({ name, weight, criteria }) => ({
          name,
          weight,
          criteria,
        })),
        question_bank: draft.interview.question_bank
          .split("\n")
          .map((line) => line.trim())
          .filter(Boolean),
      },
    };
    try {
      const res = await fetch("/config", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      if (!res.ok) {
        throw new Error(
          (await res.text()).trim() || `保存失败 (${res.status})`,
        );
      }
      window.location.reload();
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : String(err));
      setSaving(false);
    }
  }

  const keyPlaceholder = (configured: boolean) =>
    configured ? "已配置，留空保持不变" : "未配置";

  return (
    <div className="config" data-testid="config">
      <h3>LLM</h3>
      <label>
        Provider
        <input
          value={draft.llm.provider}
          onChange={(e) => updateProvider("llm", { provider: e.target.value })}
        />
      </label>
      <label>
        Base URL
        <input
          value={draft.llm.base_url}
          onChange={(e) => updateProvider("llm", { base_url: e.target.value })}
        />
      </label>
      <label>
        Model
        <input
          value={draft.llm.model}
          onChange={(e) => updateProvider("llm", { model: e.target.value })}
        />
      </label>
      <label>
        API Key
        <input
          type="password"
          value={draft.llm.api_key}
          placeholder={keyPlaceholder(config.llm.api_key_set)}
          onChange={(e) => updateProvider("llm", { api_key: e.target.value })}
        />
      </label>

      <h3>ASR</h3>
      <label>
        Provider
        <input
          value={draft.asr.provider}
          onChange={(e) => updateProvider("asr", { provider: e.target.value })}
        />
      </label>
      <label>
        Base URL
        <input
          value={draft.asr.base_url}
          onChange={(e) => updateProvider("asr", { base_url: e.target.value })}
        />
      </label>
      <label>
        Model
        <input
          value={draft.asr.model}
          onChange={(e) => updateProvider("asr", { model: e.target.value })}
        />
      </label>
      <label>
        API Key
        <input
          type="password"
          value={draft.asr.api_key}
          placeholder={keyPlaceholder(config.asr.api_key_set)}
          onChange={(e) => updateProvider("asr", { api_key: e.target.value })}
        />
      </label>

      <h3>TTS</h3>
      <label>
        Provider
        <input
          value={draft.tts.provider}
          onChange={(e) => updateTTS({ provider: e.target.value })}
        />
      </label>
      <label>
        Base URL
        <input
          value={draft.tts.base_url}
          onChange={(e) => updateTTS({ base_url: e.target.value })}
        />
      </label>
      <label>
        Model
        <input
          value={draft.tts.model}
          onChange={(e) => updateTTS({ model: e.target.value })}
        />
      </label>
      <label>
        Voice
        <input
          value={draft.tts.voice}
          onChange={(e) => updateTTS({ voice: e.target.value })}
        />
      </label>
      <label>
        Format
        <input
          value={draft.tts.format}
          onChange={(e) => updateTTS({ format: e.target.value })}
        />
      </label>
      <label>
        Sample Rate
        <input
          type="number"
          value={draft.tts.sample_rate}
          onChange={(e) => updateTTS({ sample_rate: Number(e.target.value) })}
        />
      </label>
      <label>
        API Key
        <input
          type="password"
          value={draft.tts.api_key}
          placeholder={keyPlaceholder(config.tts.api_key_set)}
          onChange={(e) => updateTTS({ api_key: e.target.value })}
        />
      </label>

      <h3>VAD</h3>
      <label>
        Threshold
        <input
          type="number"
          step="any"
          value={draft.vad.threshold}
          onChange={(e) => updateVAD({ threshold: Number(e.target.value) })}
        />
      </label>
      <label>
        Silence (ms)
        <input
          type="number"
          value={draft.vad.silence_ms}
          onChange={(e) => updateVAD({ silence_ms: Number(e.target.value) })}
        />
      </label>
      <label>
        Sample Rate
        <input
          type="number"
          value={draft.vad.sample_rate}
          onChange={(e) => updateVAD({ sample_rate: Number(e.target.value) })}
        />
      </label>

      <h3>面试约束</h3>
      <label>
        Persona
        <textarea
          value={draft.interview.persona}
          rows={2}
          onChange={(e) => updateInterview({ persona: e.target.value })}
        />
      </label>
      <h4>评分维度（rubric）</h4>
      {draft.interview.rubric.map((dimension) => (
        <div key={dimension.id} className="rubric-edit-row">
          <input
            value={dimension.name}
            placeholder="维度名"
            onChange={(e) =>
              updateRubric(dimension.id, { name: e.target.value })
            }
          />
          <input
            type="number"
            step="0.1"
            value={dimension.weight}
            placeholder="权重"
            onChange={(e) =>
              updateRubric(dimension.id, { weight: Number(e.target.value) })
            }
          />
          <input
            value={dimension.criteria}
            placeholder="评分标准"
            onChange={(e) =>
              updateRubric(dimension.id, { criteria: e.target.value })
            }
          />
          <button type="button" onClick={() => removeRubric(dimension.id)}>
            删除
          </button>
        </div>
      ))}
      <button type="button" onClick={addRubric}>
        添加维度
      </button>
      <h4>题目库</h4>
      <textarea
        value={draft.interview.question_bank}
        rows={4}
        placeholder="每行一道题"
        onChange={(e) => updateInterview({ question_bank: e.target.value })}
      />
      <div className="config-actions">
        <button type="button" onClick={saveConfig} disabled={saving}>
          {saving ? "保存中…" : "保存配置"}
        </button>
        {saveError ? <p className="error">保存失败：{saveError}</p> : null}
        <p className="note">
          保存后写入 config.yaml 并热重建 Core
          运行时，页面会自动刷新应用新配置（Core 无需重启）。
        </p>
      </div>
    </div>
  );
}
