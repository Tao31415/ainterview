import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";

import type { PracticeConfig } from "./transport";

type PracticeRubricDimension = PracticeConfig["rubric"][number];

interface Props {
  onSelectionChange?: (id: string) => void;
}

interface Draft {
  id: string;
  name: string;
  persona: string;
  rubric: (PracticeRubricDimension & { rowId: string })[];
  questionBank: string;
}

let nextRow = 0;
function rowId() {
  nextRow += 1;
  return String(nextRow);
}

const selectionKey = "ainterview.selectedPracticeConfig";

function storedSelection() {
  try {
    return localStorage.getItem(selectionKey) ?? "";
  } catch {
    return "";
  }
}

function rememberSelection(id: string) {
  try {
    localStorage.setItem(selectionKey, id);
  } catch {
    // The in-memory selection is still usable in restricted browser profiles.
  }
}

function toDraft(config: PracticeConfig | null): Draft {
  return {
    id: config?.id ?? "",
    name: config?.name ?? "",
    persona: config?.persona ?? "",
    rubric: (config?.rubric ?? []).map((dimension) => ({
      ...dimension,
      rowId: rowId(),
    })),
    questionBank: (config?.question_bank ?? []).join("\n"),
  };
}

async function fetchPracticeConfigs(): Promise<PracticeConfig[]> {
  const response = await fetch("/practice-configs");
  if (!response.ok)
    throw new Error(`practice config fetch failed: ${response.status}`);
  return response.json();
}

function payload(draft: Draft) {
  return {
    name: draft.name,
    persona: draft.persona,
    rubric: draft.rubric.map(({ name, weight, criteria }) => ({
      name,
      weight,
      criteria,
    })),
    question_bank: draft.questionBank
      .split("\n")
      .map((line) => line.trim())
      .filter(Boolean),
  };
}

export function PracticeConfigPanel({ onSelectionChange }: Props) {
  const client = useQueryClient();
  const configs = useQuery({
    queryKey: ["practice-configs"],
    queryFn: fetchPracticeConfigs,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const [selectedId, setSelectedId] = useState(storedSelection);
  const [edits, setEdits] = useState<Draft | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const selected =
    configs.data?.find((item) => item.id === selectedId) ?? configs.data?.[0];
  const savedDraft = useMemo(() => toDraft(selected ?? null), [selected]);
  const draft = edits ?? savedDraft;

  // Only a saved selection can start a session. Refetching the list must
  // neither overwrite an unsaved draft nor turn a new record into an update.
  useEffect(() => {
    if (selected) rememberSelection(selected.id);
    onSelectionChange?.(selected?.id ?? "");
  }, [selected, onSelectionChange]);

  function select(id: string) {
    setSelectedId(id);
    setEdits(null);
    setError(null);
  }

  function newConfig() {
    setEdits(toDraft(null));
    setError(null);
  }

  function update(patch: Partial<Draft>) {
    setEdits({ ...draft, ...patch });
    setError(null);
  }

  function updateRubric(
    rowIdValue: string,
    patch: Partial<PracticeRubricDimension>,
  ) {
    update({
      rubric: draft.rubric.map((row) =>
        row.rowId === rowIdValue ? { ...row, ...patch } : row,
      ),
    });
  }

  async function save() {
    setSaving(true);
    setError(null);
    try {
      const path = draft.id
        ? `/practice-configs/${encodeURIComponent(draft.id)}`
        : "/practice-configs";
      const response = await fetch(path, {
        method: draft.id ? "PUT" : "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload(draft)),
      });
      if (!response.ok) {
        throw new Error((await response.text()).trim() || "保存练习配置失败");
      }
      const saved = (await response.json()) as PracticeConfig;
      client.setQueryData<PracticeConfig[]>(
        ["practice-configs"],
        (list = []) =>
          list.some((item) => item.id === saved.id)
            ? list.map((item) => (item.id === saved.id ? saved : item))
            : [...list, saved],
      );
      select(saved.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  }

  return (
    <section className="practice-config config" data-testid="practice-config">
      <div className="section-heading">
        <h3>练习配置</h3>
        <button
          type="button"
          disabled={saving || !selected}
          onClick={newConfig}
        >
          新建配置
        </button>
      </div>
      {configs.isError ? (
        <p className="error">
          无法读取练习配置，请检查 Core 进程。{" "}
          <button type="button" onClick={() => void configs.refetch()}>
            重试加载
          </button>
        </p>
      ) : configs.isPending ? (
        <p className="hint">练习配置加载中…</p>
      ) : (
        <>
          <label>
            下场练习配置
            <select
              aria-label="当前练习配置"
              disabled={saving}
              value={selected?.id ?? ""}
              onChange={(event) => select(event.target.value)}
            >
              {configs.data.map((config) => (
                <option key={config.id} value={config.id}>
                  {config.name}
                </option>
              ))}
            </select>
          </label>
          <p className="hint">
            切换或保存后从下一场生效。进行中的会话沿用开场时的角色、题目库和评分维度。
          </p>
          <fieldset disabled={saving} className="practice-config-editor">
            <legend>{draft.id ? "编辑所选配置" : "新建练习配置"}</legend>
            <label>
              配置名称
              <input
                value={draft.name}
                placeholder="例如：后端岗位"
                onChange={(event) => update({ name: event.target.value })}
              />
            </label>
            <label>
              面试官角色
              <textarea
                rows={2}
                value={draft.persona}
                onChange={(event) => update({ persona: event.target.value })}
              />
            </label>
            <h4>评分维度</h4>
            {draft.rubric.map((dimension) => (
              <div key={dimension.rowId} className="rubric-edit-row">
                <input
                  value={dimension.name}
                  placeholder="维度名"
                  onChange={(event) =>
                    updateRubric(dimension.rowId, { name: event.target.value })
                  }
                />
                <input
                  type="number"
                  step="any"
                  value={dimension.weight}
                  placeholder="权重"
                  onChange={(event) =>
                    updateRubric(dimension.rowId, {
                      weight: Number(event.target.value),
                    })
                  }
                />
                <input
                  value={dimension.criteria}
                  placeholder="评分标准"
                  onChange={(event) =>
                    updateRubric(dimension.rowId, {
                      criteria: event.target.value,
                    })
                  }
                />
                <button
                  type="button"
                  aria-label={`删除维度 ${dimension.name || "未命名"}`}
                  onClick={() =>
                    update({
                      rubric: draft.rubric.filter(
                        (row) => row.rowId !== dimension.rowId,
                      ),
                    })
                  }
                >
                  删除
                </button>
              </div>
            ))}
            <button
              type="button"
              onClick={() =>
                update({
                  rubric: [
                    ...draft.rubric,
                    { rowId: rowId(), name: "", weight: 0, criteria: "" },
                  ],
                })
              }
            >
              添加练习评分维度
            </button>
            <label>
              题目库（每行一道题）
              <textarea
                rows={4}
                value={draft.questionBank}
                onChange={(event) =>
                  update({ questionBank: event.target.value })
                }
              />
            </label>
            <div className="config-actions">
              <button
                type="button"
                className="primary"
                disabled={saving}
                onClick={() => void save()}
              >
                {saving ? "保存中…" : "保存练习配置"}
              </button>
              {edits && (
                <button
                  type="button"
                  onClick={() => select(selected?.id ?? "")}
                >
                  取消编辑
                </button>
              )}
              {error && (
                <p className="error" role="alert">
                  {error}
                </p>
              )}
            </div>
          </fieldset>
        </>
      )}
    </section>
  );
}
