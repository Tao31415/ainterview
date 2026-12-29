import { useQuery } from "@tanstack/react-query";
import { useState } from "react";

let nextId = 0;
function nextRowId() {
  return String(++nextId);
}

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
    rubric?: RubricDimension[] | null;
    question_bank?: string[] | null;
  };
}

interface ProviderDraft extends Omit<ProviderConfig, "api_key_set"> {
  api_key: string;
}

interface TTSDraft extends ProviderDraft {
  voice: string;
  format: string;
  sample_rate: number;
}

interface InterviewDraft {
  persona: string;
  rubric: (RubricDimension & { id: string })[];
  question_bank: string;
}

interface ConfigDraft {
  llm: ProviderDraft;
  asr: ProviderDraft;
  tts: TTSDraft;
  vad: VADConfig;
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
      persona: config.interview?.persona ?? "",
      rubric: (config.interview?.rubric ?? []).map((dimension) => ({
        id: nextRowId(),
        name: dimension.name,
        weight: dimension.weight,
        criteria: dimension.criteria,
      })),
      question_bank: (config.interview?.question_bank ?? []).join("\n"),
    },
  };
}

async function fetchConfig(): Promise<AppConfig> {
  const res = await fetch("/config");
  if (!res.ok) {
    throw new Error(`config fetch failed: ${res.status}`);
  }
  return res.json();
}

export function ConfigPanel() {
  const config = useQuery({
    queryKey: ["config"],
    queryFn: fetchConfig,
    retry: false,
    refetchOnWindowFocus: false,
  });
  return (
    <section className="panel settings" aria-labelledby="settings-title">
      <h2 id="settings-title">配置</h2>
      {config.data ? (
        <ConfigEditor config={config.data} />
      ) : config.isError ? (
        <p className="error">
          无法读取配置，请检查 Core 进程。{" "}
          <button type="button" onClick={() => void config.refetch()}>
            重试加载
          </button>
        </p>
      ) : (
        <p>配置加载中…</p>
      )}
    </section>
  );
}

function ConfigEditor({ config }: { config: AppConfig }) {
  const [draft, setDraft] = useState(() => toConfigDraft(config));
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  function updateSection<K extends keyof ConfigDraft>(
    section: K,
    patch: Partial<ConfigDraft[K]>,
  ) {
    setSaveError(null);
    setDraft((prev) => ({
      ...prev,
      [section]: { ...prev[section], ...patch },
    }));
  }

  function updateInterview(patch: Partial<InterviewDraft>) {
    updateSection("interview", patch);
  }

  function updateRubric(id: string, patch: Partial<RubricDimension>) {
    updateInterview({
      rubric: draft.interview.rubric.map((row) =>
        row.id === id ? { ...row, ...patch } : row,
      ),
    });
  }

  function addRubric() {
    updateInterview({
      rubric: [
        ...draft.interview.rubric,
        { id: nextRowId(), name: "", weight: 0.1, criteria: "" },
      ],
    });
  }

  function removeRubric(id: string) {
    updateInterview({
      rubric: draft.interview.rubric.filter((row) => row.id !== id),
    });
  }

  async function saveConfig() {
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
      window.scrollTo(0, 0);
      window.location.reload();
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : String(err));
      setSaving(false);
    }
  }

  const providers = [
    {
      key: "llm",
      title: "对话生成 · LLM",
      choices: ["openai", "openai-compatible", "anthropic"],
      model: "填写模型名称",
    },
    {
      key: "asr",
      title: "语音识别 · ASR",
      choices: ["openai", "openai-compatible", "deepgram"],
      model: "留空使用默认模型",
    },
    {
      key: "tts",
      title: "语音合成 · TTS",
      choices: ["openai", "openai-compatible", "elevenlabs"],
      model: "留空使用默认模型",
    },
  ] as const;

  return (
    <form
      className="config"
      data-testid="config"
      onSubmit={(event) => {
        event.preventDefault();
        if (!saving) void saveConfig();
      }}
    >
      <p className="hint">
        首次使用可先配置对话生成。保存后页面自动刷新，请重新检查模型。
      </p>
      <div className="config-actions">
        <button type="submit" className="primary" disabled={saving}>
          {saving ? "保存中…" : "保存配置"}
        </button>
        {saveError && (
          <p className="error" role="alert">
            保存失败：{saveError}
          </p>
        )}
      </div>
      {providers.map(({ key, title, choices, model }) => (
        <details key={key} open={key === "llm"} data-testid={`config-${key}`}>
          <summary>{title}</summary>
          <label>
            Provider
            <input
              value={draft[key].provider}
              placeholder="openai"
              list={`${key}-options`}
              onChange={(e) => updateSection(key, { provider: e.target.value })}
            />
            <datalist id={`${key}-options`}>
              {choices.map((value) => (
                <option key={value} value={value}>
                  {value}
                </option>
              ))}
            </datalist>
          </label>
          <label>
            Base URL
            <input
              value={draft[key].base_url}
              placeholder="留空使用服务商默认地址"
              onChange={(e) => updateSection(key, { base_url: e.target.value })}
            />
          </label>
          <label>
            Model
            <input
              value={draft[key].model}
              placeholder={model}
              onChange={(e) => updateSection(key, { model: e.target.value })}
            />
          </label>
          {key === "tts" && (
            <>
              <label>
                Voice
                <input
                  value={draft.tts.voice}
                  onChange={(e) =>
                    updateSection("tts", { voice: e.target.value })
                  }
                />
              </label>
              <label>
                Format
                <input
                  value={draft.tts.format}
                  onChange={(e) =>
                    updateSection("tts", { format: e.target.value })
                  }
                />
              </label>
              <label>
                Sample Rate
                <input
                  type="number"
                  value={draft.tts.sample_rate}
                  onChange={(e) =>
                    updateSection("tts", {
                      sample_rate: Number(e.target.value),
                    })
                  }
                />
              </label>
            </>
          )}
          <label>
            API Key
            <input
              type="password"
              autoComplete="off"
              value={draft[key].api_key}
              placeholder={
                config[key].api_key_set ? "已配置，留空保持不变" : "未配置"
              }
              onChange={(e) => updateSection(key, { api_key: e.target.value })}
            />
          </label>
        </details>
      ))}
      <details>
        <summary>语音判停 · VAD</summary>
        <label>
          Threshold
          <input
            type="number"
            step="any"
            value={draft.vad.threshold}
            onChange={(e) =>
              updateSection("vad", { threshold: Number(e.target.value) })
            }
          />
        </label>
        <label>
          Silence (ms)
          <input
            type="number"
            value={draft.vad.silence_ms}
            onChange={(e) =>
              updateSection("vad", { silence_ms: Number(e.target.value) })
            }
          />
        </label>
        <label>
          Sample Rate
          <input
            type="number"
            value={draft.vad.sample_rate}
            onChange={(e) =>
              updateSection("vad", { sample_rate: Number(e.target.value) })
            }
          />
        </label>
      </details>
      <details open>
        <summary>面试约束</summary>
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
              step="any"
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
      </details>
    </form>
  );
}
