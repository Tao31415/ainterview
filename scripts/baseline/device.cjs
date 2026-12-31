// Offline only. These are human-reviewed dual-track boundaries, never the
// synthetic spans or estimated WebSocket playback times of the loopback run.
const { isDeepStrictEqual } = require("node:util");
const { distribution } = require("./report.cjs");
const { samples } = require("./provider.cjs");

const schema = "m2-device-v1";
const modes = ["opus", "pcm"];
const strategies = ["whole", "sentence"];
const settings = [
  "commit",
  "machine",
  "os",
  "browser",
  "microphone",
  "speaker",
  "volume",
  "network",
  "llm",
  "asr",
  "tts",
  "voice",
  "vad",
  "practice",
];
const count = (n) => Number.isSafeInteger(n) && n >= 0;
const positive = (n) => count(n) && n > 0;
const label = (s) => typeof s === "string" && s.trim().length > 0;
class ObservationError extends Error {}
function requireField(ok, reason) {
  if (!ok) throw new ObservationError(reason);
}

function template(runs = 3) {
  requireField(positive(runs), "--runs 需要正整数");
  const captures = [];
  for (const mode of modes) {
    for (const synthesis of strategies) {
      captures.push({
        mode,
        synthesis,
        physicalDevice: null,
        realProviders: null,
        environment: {
          ...Object.fromEntries(settings.map((k) => [k, null])),
          recorderHz: null,
        },
        groups: Array.from({ length: runs }, () => ({
          inputSet: null,
          syncFrame: null,
          syncUs: null,
          completed: null,
          reviewed: null,
          turns: samples.map(({ name }) => ({
            sample: name,
            speechEnd: null,
            endpointsUs: null,
            generatedUs: null,
            firstPlay: null,
            ...(name === "interrupt"
              ? { bargeStart: null, oldStop: null, missed: null }
              : {}),
            result: null,
            requests: null,
            falseInterrupt: null,
            resumed: null,
          })),
        })),
      });
    }
  }
  return { schema, runs, captures };
}

function analyze(group, rate, synthesis, location) {
  const { turns, syncFrame, syncUs } = group;
  requireField(count(syncFrame) && positive(syncUs), `${location} 缺同步标定`);
  requireField(
    group.reviewed === true && typeof group.completed === "boolean",
    `${location} 请复核双轨边界和会话完成状态`,
  );
  requireField(
    Array.isArray(turns) && turns.length === samples.length,
    `${location} 需要五轮样本`,
  );
  // Subtract the anchor before converting to avoid rounding Unix timestamps.
  const us = (frame) => ((frame - syncFrame) * 1000000) / rate;
  const ms = (frames) => (frames * 1000) / rate;
  let previousEnd = syncFrame;
  return samples.map(({ name }, i) => {
    const t = turns[i];
    const check = (ok, reason) =>
      requireField(ok, `${location} ${name} · ${reason}`);
    check(t?.sample === name, "样本缺失或顺序不符");
    const { speechEnd, endpointsUs, generatedUs, firstPlay, result, requests } =
      t;
    const ok = result === "ok";
    check(
      ["ok", "asr", "llm", "tts", "playback", "timeout"].includes(result),
      "缺少结果或失败类别",
    );
    check(
      count(requests) && count(t.falseInterrupt) && count(t.resumed),
      "缺少请求或错误计数",
    );
    check(
      count(speechEnd) && speechEnd > previousEnd,
      "说完位置或轮次顺序有误",
    );
    check(
      Array.isArray(endpointsUs) &&
        endpointsUs.length > 0 &&
        endpointsUs.every(
          (at, j) =>
            positive(at) &&
            (j ? at > endpointsUs[j - 1] : at - syncUs > us(previousEnd)),
        ),
      "缺少判停时点或顺序有误",
    );
    const endpoint = endpointsUs.at(-1);
    const early = endpointsUs.filter(
      (at) => at - syncUs < us(speechEnd),
    ).length;
    const control = name === "failure";
    if (ok || control || result === "tts" || result === "playback") {
      check(positive(requests), "未记录合成请求");
      check(positive(generatedUs), "缺少全文结束时点");
    }
    if (generatedUs !== null) {
      check(positive(generatedUs) && generatedUs >= endpoint, "全文早于判停");
      if (i + 1 < turns.length)
        check(
          generatedUs - syncUs < us(turns[i + 1]?.speechEnd),
          "全文结束时点跨轮",
        );
    }
    if (control)
      check(
        result === "tts" && firstPlay === null,
        "未复现无起播的合成失败对照",
      );
    if (ok || firstPlay !== null) {
      check(
        positive(firstPlay) &&
          firstPlay > speechEnd &&
          us(firstPlay) >= endpoint - syncUs &&
          positive(requests),
        "缺少起播或起播顺序有误",
      );
      if (synthesis === "whole")
        check(
          positive(generatedUs) && us(firstPlay) >= generatedUs - syncUs,
          "整段起播早于全文结束",
        );
    }
    previousEnd = firstPlay ?? speechEnd;
    let interruptMs = null;
    if (name === "interrupt") {
      const { bargeStart, oldStop, missed } = t;
      check(missed === 0 || missed === 1, "缺少漏打断记录");
      if (ok || bargeStart !== null || oldStop !== null) {
        check(
          positive(firstPlay) &&
            positive(bargeStart) &&
            positive(oldStop) &&
            firstPlay < bargeStart &&
            bargeStart <= oldStop &&
            bargeStart < turns[i + 1]?.speechEnd,
          "未确认起声时旧音仍在播放",
        );
        if (ok)
          check(
            generatedUs - syncUs <= us(bargeStart),
            "打断时全文尚未生成，需重测播放中打断",
          );
        if (ok && !missed) interruptMs = ms(oldStop - bargeStart);
      }
    }
    return {
      ...t,
      ok,
      early,
      interruptMs,
      waitMs: ok ? ms(firstPlay - speechEnd) : null,
      endpointMs:
        ok && endpointsUs.length === 1 && !early
          ? (endpoint - syncUs - us(speechEnd)) / 1000
          : null,
      leadMs: ok ? (generatedUs - syncUs - us(firstPlay)) / 1000 : null,
    };
  });
}

function summarize(capture, reference, runs, location) {
  const { environment: env, groups } = capture;
  requireField(
    capture.physicalDevice === true && capture.realProviders === true,
    `${location} 缺真实设备或服务商确认`,
  );
  for (const k of settings)
    requireField(label(env?.[k]), `${location} 请填写环境字段 ${k}`);
  requireField(
    positive(env.recorderHz) && isDeepStrictEqual(env, reference.environment),
    `${location} 设备、浏览器、模型或其他环境不一致`,
  );
  requireField(
    Array.isArray(groups) && groups.length === runs,
    `${location} 组数不符`,
  );
  const turns = groups.flatMap((g, i) => {
    const tag = `${location} 第 ${i + 1} 组`;
    requireField(
      label(g?.inputSet) && g.inputSet === reference.groups[i].inputSet,
      `${tag} 输入样本不匹配`,
    );
    return analyze(g, env.recorderHz, capture.synthesis, tag);
  });
  const sum = (key) => turns.reduce((total, t) => total + t[key], 0);
  const dist = (key) => distribution(turns.map((t) => t[key]));
  const success = turns.filter((t) => t.ok).length;
  return {
    completed: groups.every((g) => g.completed),
    success,
    failed: turns.length - success,
    wait: dist("waitMs"),
    endpoint: dist("endpointMs"),
    interrupt: dist("interruptMs"),
    falseInterrupt: sum("falseInterrupt"),
    missed: turns.filter((t) => t.sample === "interrupt" && t.missed).length,
    early: sum("early"),
    resumed: sum("resumed"),
    requests: sum("requests"),
    turns,
  };
}

function review(data) {
  requireField(
    data?.schema === schema &&
      positive(data.runs) &&
      Array.isArray(data.captures) &&
      data.captures.length === 4,
    "需要独立的双通道实测记录",
  );
  const { captures, runs } = data;
  const reference = captures.find(
    (c) => c?.mode === "opus" && c.synthesis === "whole",
  );
  requireField(reference, "opus whole 缺少对照");
  // All sessions run on the same host. A Core endpoint in Unix microseconds
  // cannot represent two independent utterances in the paired trial.
  const usedEndpoints = new Set();
  return modes.map((mode) => {
    const [whole, sentence] = strategies.map((strategy) => {
      const capture = captures.find(
        (c) => c?.mode === mode && c.synthesis === strategy,
      );
      const location = `${mode} ${strategy}`;
      requireField(capture, `${location} 缺少对照`);
      const summary = summarize(capture, reference, runs, location);
      for (const turn of summary.turns) {
        for (const at of turn.endpointsUs) {
          requireField(!usedEndpoints.has(at), `${location} 重复使用判停记录`);
          usedEndpoints.add(at);
        }
      }
      return summary;
    });
    const issues = [];
    if (!whole.completed || !sentence.completed) issues.push("练习未完成");
    if ([whole, sentence].some((s) => s.failed !== runs))
      issues.push("存在计划外失败，需重测成对样本");
    if (
      sentence.turns.some((t) => t.sample === "long" && t.ok && t.leadMs <= 0)
    )
      issues.push("长回复未在全文结束前起播");
    const incomplete = [whole, sentence].some(
      (s) =>
        s.wait.n !== runs * 4 ||
        s.endpoint.n !== runs * 4 ||
        s.interrupt.n !== runs,
    );
    if (incomplete) issues.push("时延样本不完整，需重测");
    else {
      if (sentence.wait.median >= whole.wait.median)
        issues.push("等待中位数未下降");
      if (sentence.wait.p95 > whole.wait.p95) issues.push("等待 P95 上升");
      if (
        sentence.interrupt.median > whole.interrupt.median ||
        sentence.interrupt.p95 > whole.interrupt.p95
      )
        issues.push("打断等待变长");
    }
    for (const [key, name] of [
      ["falseInterrupt", "误打断"],
      ["missed", "漏打断"],
      ["early", "提前截断"],
    ])
      if (sentence[key] > whole[key]) issues.push(`${name}增加`);
    if (whole.resumed || sentence.resumed) issues.push("旧音频复播");
    const changes = sentence.turns.map(
      (t, i) => t.requests - whole.turns[i].requests,
    );
    return { mode, whole, sentence, changes, issues, incomplete };
  });
}
module.exports = { template, review, ObservationError };
