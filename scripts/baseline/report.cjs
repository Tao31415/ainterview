// Rebuild every derived field from the capture, including failures. Never
// trust a previously saved summary when reading an observation file.
const assert = require("node:assert/strict");
const { samples } = require("./provider.cjs");

const round = (value) => Math.round(value * 1000) / 1000;
function distribution(values) {
  const data = values.filter(Number.isFinite).sort((a, b) => a - b);
  const n = data.length;
  if (!n) return { n, median: null, p95: null };
  return {
    n,
    median: round(
      (data[Math.floor((n - 1) / 2)] + data[Math.floor(n / 2)]) / 2,
    ),
    p95: round(data[Math.ceil(0.95 * n) - 1]),
  };
}

function analyzeGroup(group, number) {
  const { turns, spans, events, rate } = group;
  assert.equal(rate, 48000);
  assert.deepEqual(
    turns.map((t) => t.sample),
    samples.map((s) => s.name),
  );
  const ms = (frame) => (frame * 1000) / rate;
  const onset = turns.map(
    ({ startFrame }) => spans[0].find(([a]) => a >= startFrame)?.[0],
  );
  // WebSocket events use the host clock, rendering uses sample indices.
  // Allow a render quantum and callback jitter only for associating evidence.
  const jitter = 12;
  const barge = events.filter((e) => e.kind === "barge-in");
  return turns.map((row, i) => {
    const { sample, origin, startFrame, endpoint, generated, requests, asr } =
      row;
    const next = turns[i + 1]?.startFrame ?? group.frame;
    const incoming = spans[0].filter(([a]) => a >= startFrame && a < next);
    const end = incoming.at(-1)?.[1];
    const interrupt = sample === "interrupt";
    const failure = sample === "failure";
    // The fifth reply is a deliberate HTTP 400. Any sound after the
    // interrupted reply stops, through the end of the group, is unexpected.
    const outgoing = spans[1].filter(
      ([a]) => a >= startFrame && (interrupt || a < next),
    );
    const [first, last] = outgoing[0] ?? [];
    const startAt = origin + ms(startFrame);
    const inputEnd = origin + ms(end);
    const playback = origin + ms(first);
    const eventTimes = (kind) =>
      events.filter(
        (e) => e.kind === kind && e.at >= startAt && e.at < origin + ms(next),
      );
    const packet = eventTimes("packet")[0]?.at;
    const stages = eventTimes("error").map((e) => e.stage);
    const issues = [];
    const requireValue = (condition, reason) => {
      if (!condition) issues.push(reason);
    };
    requireValue(!row.timeout, "timeout");
    requireValue(
      incoming.length === Math.ceil(samples[i].speechMs.length / 2) &&
        Math.abs(onset[i] - startFrame) < rate * 0.01 &&
        Math.abs(
          ms(end - startFrame) - samples[i].speechMs.reduce((a, b) => a + b, 0),
        ) < 10,
      "input",
    );
    requireValue(endpoint.length === 1 && endpoint[0] >= inputEnd, "endpoint");
    requireValue(asr.length === 1 && asr[0] >= endpoint[0], "asr");
    requireValue(
      generated.length === 1 &&
        generated[0] >= asr[0] &&
        eventTimes("llm.done").length === 1,
      "generation",
    );
    requireValue(
      requests.length === 1 &&
        requests[0].at >= generated[0] &&
        requests[0].characters === (sample === "long" ? 180 : 4),
      "synthesis",
    );
    if (sample === "long")
      requireValue(generated[0] - asr[0] >= 240, "delayed_tail");
    const early = endpoint.filter(
      (at) => Number.isFinite(at) && at < inputEnd,
    ).length;
    const cut = interrupt ? onset[i + 1] : undefined;
    const stop = origin + ms(last);
    const cutAt = origin + ms(cut);
    const unexpectedStop = barge.some(
      ({ at }) =>
        at >= playback &&
        at <= stop + jitter &&
        (!interrupt || at < cutAt - jitter),
    );
    let missed = 0;
    let resumed = 0;
    let interruption = null;
    if (failure) {
      requireValue(
        requests[0]?.status === 400 &&
          stages.length === 1 &&
          stages[0] === "tts" &&
          packet === undefined &&
          first === undefined,
        "failure_control",
      );
    } else {
      requireValue(!stages.length && requests[0]?.status === 200, "provider");
      // The provider prefixes every reply with 120 ms of silence.
      requireValue(
        packet >= generated[0] && playback - packet >= 80 && first > end,
        "render",
      );
      if (interrupt) {
        const active = first < cut && cut <= last;
        requireValue(active, "overlap");
        const signaled = barge.some(
          (e) => e.at >= cutAt - jitter && e.at <= stop + jitter,
        );
        missed = Number(active && (!signaled || ms(last - first) >= 1580));
        resumed = outgoing.filter(([a]) => a > last && a > cut).length;
        requireValue(!missed, "missed");
        requireValue(!resumed, "resumed");
        requireValue(requests[0]?.cancelled >= cutAt - jitter, "cancellation");
        requireValue(group.frame >= cut + rate * 1.9, "observation");
        if (active && !missed) interruption = round(ms(last - cut));
      } else {
        requireValue(
          outgoing.length === 1 && ms(last - first) >= 300,
          "incomplete_audio",
        );
      }
    }
    const falseInterrupt = Number(
      unexpectedStop && (interrupt ? last < cut : ms(last - first) < 300),
    );
    requireValue(!falseInterrupt, "false_interrupt");
    requireValue(!early, "truncated");
    const ok = !failure && !issues.length;
    const at = (value) =>
      Number.isFinite(value) ? round(value - origin) : null;
    return {
      group: number,
      sample,
      ok,
      issues,
      errors: stages,
      // All times relative to this turn's calibrated audio clock origin.
      speechEndMs: at(inputEnd),
      endpointMs: at(endpoint[0]),
      generatedMs: at(generated[0]),
      firstPacketMs: at(packet),
      firstPlayMs: at(playback),
      bargeStartMs: at(cutAt),
      oldStopMs: interrupt ? at(stop) : null,
      waitMs: ok ? round(ms(first - end)) : null,
      endpointDelayMs:
        endpoint.length === 1 && endpoint[0] >= inputEnd
          ? round(endpoint[0] - inputEnd)
          : null,
      interruptMs: interruption,
      requests: requests.length,
      falseInterrupt,
      missed,
      early,
      resumed,
    };
  });
}

function summarize(data) {
  assert.equal(data.schema, 1);
  assert.equal(data.synthesis, "whole");
  assert.equal(data.environment, "loopback");
  assert.deepEqual(data.samples, samples);
  assert.deepEqual(
    data.channels.map((c) => c.mode),
    ["opus", "pcm"],
  );
  const runs = data.channels[0].groups.length;
  assert.ok(runs > 0);
  return data.channels.map(({ mode, groups, device, browser, models, vad }) => {
    assert.ok(
      device &&
        browser &&
        models?.llm &&
        models.asr &&
        models.tts &&
        vad?.silence_ms,
      "测量环境信息不完整",
    );
    assert.equal(groups.length, runs);
    const turns = groups.flatMap((g, i) => analyzeGroup(g, i + 1));
    const sum = (key) => turns.reduce((acc, t) => acc + t[key], 0);
    const dist = (key) =>
      distribution(turns.filter((t) => t.ok).map((t) => t[key]));
    const success = turns.filter((t) => t.ok).length;
    return {
      mode,
      total: turns.length,
      success,
      failed: turns.length - success,
      invalid: turns.filter((t) => t.issues.length > 0).length,
      missing: turns.filter(
        (t) =>
          t.speechEndMs === null ||
          t.endpointMs === null ||
          t.generatedMs === null ||
          (t.sample !== "failure" && t.firstPlayMs === null) ||
          (t.sample === "interrupt" &&
            (t.bargeStartMs === null || t.oldStopMs === null)),
      ).length,
      wait: dist("waitMs"),
      endpoint: dist("endpointDelayMs"),
      interrupt: dist("interruptMs"),
      falseInterrupt: sum("falseInterrupt"),
      missed: sum("missed"),
      early: sum("early"),
      resumed: sum("resumed"),
      requests: sum("requests"),
      turns,
    };
  });
}
module.exports = { summarize, analyzeGroup, distribution };
