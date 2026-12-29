const assert = require("node:assert/strict");
const test = require("node:test");
const { execFileSync } = require("node:child_process");
const { summarize, distribution, analyzeGroup } = require("./report.cjs");
const original = require("../../docs/measurements/whole-utterance.json");
const sample = () => structuredClone(original.channels[0].groups[0]);

test("median averages the middle pair, P95 uses nearest rank, missing is not zero", () => {
  assert.deepEqual(distribution([null, undefined]), {
    n: 0,
    median: null,
    p95: null,
  });
  assert.deepEqual(distribution([5, 0, 2]), { n: 3, median: 2, p95: 5 });
  assert.deepEqual(distribution(Array.from({ length: 20 }, (_, i) => 20 - i)), {
    n: 20,
    median: 10.5,
    p95: 19,
  });
});

test("replay both channels, excluding failed turns only from latency distributions", () => {
  const summary = summarize({ ...original, summary: [{ success: 999 }] });
  assert.deepEqual(
    summary.map((s) => s.mode),
    ["opus", "pcm"],
  );
  for (const s of summary) {
    assert.deepEqual(
      [s.total, s.success, s.failed, s.invalid, s.requests],
      [15, 12, 3, 0, 15],
    );
    assert.deepEqual([s.wait.n, s.endpoint.n, s.interrupt.n], [12, 12, 3]);
    assert.deepEqual(
      [s.falseInterrupt, s.missed, s.early, s.resumed],
      [0, 0, 0, 0],
    );
    for (const t of s.turns) {
      assert.equal(t.requests, 1);
      if (t.ok) {
        assert.ok(t.firstPlayMs - t.firstPacketMs >= 80);
        assert.ok(t.firstPlayMs > t.generatedMs);
        assert.ok(Math.abs(t.waitMs - (t.firstPlayMs - t.speechEndMs)) < 0.002);
      } else {
        assert.equal(t.sample, "failure");
        assert.equal(t.waitMs, null);
        assert.equal(t.firstPlayMs, null);
        assert.deepEqual(t.errors, ["tts"]);
      }
    }
  }
  assert.deepEqual(summary[0].wait, { n: 12, median: 754.354, p95: 1005.021 });
  assert.deepEqual(summary[1].wait, { n: 12, median: 737.313, p95: 992.646 });
});

test("packet without rendered audio is a failure, not a fast response", () => {
  const g = sample();
  g.spans[1].shift();
  const [t] = analyzeGroup(g, 1);
  assert.equal(t.firstPlayMs, null);
  assert.ok(t.issues.includes("render"));
  assert.equal(t.waitMs, null);
  assert.equal(t.requests, 1);
});

test("earlier-than-end ASR boundary and duplicate endpoint are counted", () => {
  const g = sample();
  const t = g.turns[0];
  t.endpoint.unshift(t.origin + g.spans[0][0][1] / 48 + 50);
  const [result] = analyzeGroup(g, 1);
  assert.equal(result.early, 1);
  assert.equal(result.endpointDelayMs, null);
  assert.equal(result.ok, false);
});

test("a barge-in that actually cuts background playback is a false interrupt", () => {
  const g = sample();
  const [start] = g.spans[1][1];
  g.spans[1][1][1] = start + 4000;
  g.events.push({
    kind: "barge-in",
    at: g.turns[1].origin + (start + 3800) / 48,
  });
  const items = analyzeGroup(g, 1);
  assert.equal(items[0].falseInterrupt, 0);
  assert.equal(items[1].falseInterrupt, 1);
  assert.equal(items[1].ok, false);
});

test("natural end and absent barge-in cannot pass as a timely stop", () => {
  const g = sample();
  g.spans[1][3][1] = g.spans[1][3][0] + 48000 * 1.6;
  const t = analyzeGroup(g, 1)[3];
  assert.equal(t.missed, 1);
  assert.equal(t.interruptMs, null);
  const other = sample();
  other.events = other.events.filter((e) => e.kind !== "barge-in");
  assert.equal(analyzeGroup(other, 1)[3].missed, 1);
});

test("cancelling the source is insufficient when the HTTP body remains live or audio resumes", () => {
  const g = sample();
  const last = g.spans[1][3][1];
  g.spans[1].push([last + 2000, last + 5600]);
  g.turns[3].requests[0].cancelled = undefined;
  const t = analyzeGroup(g, 1)[3];
  assert.ok(t.issues.includes("cancellation"));
  assert.equal(t.resumed, 1);
  assert.equal(t.ok, false);
});

test("failed or additional HTTP attempts still contribute to totals", () => {
  const d = structuredClone(original);
  const group = d.channels[0].groups[0];
  group.turns[4].requests.push({ ...group.turns[4].requests[0] });
  group.turns[2].requests[0].at = group.turns[2].generated[0] - 1;
  const [s] = summarize(d);
  assert.equal(s.requests, 16);
  assert.equal(s.invalid, 2);
  assert.equal(s.wait.n, 11);
});

test("missing measured input, a timeout or an incomplete observation invalidates the turn", () => {
  const g = sample();
  g.spans[0].shift();
  g.turns[2].timeout = true;
  g.frame = g.turns.at(-1).startFrame + 48000;
  const results = analyzeGroup(g, 1);
  assert.ok(results[0].issues.includes("input"));
  assert.ok(results[2].issues.includes("timeout"));
  assert.ok(results[3].issues.includes("observation"));
});

test("reject incomplete or mixed capture files", () => {
  const d = structuredClone(original);
  d.channels[1].groups.pop();
  assert.throws(() => summarize(d));
  assert.throws(() => summarize({ ...original, environment: "live" }));
  assert.throws(() => summarize({ ...original, channels: [] }));
});

test("the CLI replays without Playwright and refuses invalid run counts and clobbering", () => {
  const file = require.resolve("../../docs/measurements/whole-utterance.json");
  const run = (...args) =>
    execFileSync(
      process.execPath,
      [require.resolve("../measure-baseline.cjs"), ...args],
      { encoding: "utf8", stdio: "pipe", env: {} },
    );
  assert.match(run("--report", file), /成功 12，失败 3/);
  assert.throws(() => run("--runs", "0"), /正整数/);
  assert.throws(() => run("--out", file), /文件已存在/);
  assert.throws(() => run("--report", file, "--runs", "2"), /复算/);
});

test("missing or inverted observations cannot turn into zeroes or negative latencies", () => {
  const d = structuredClone(original);
  const g = d.channels[0].groups[0];
  const cut = g.spans[0].at(-1)[0];
  g.spans[1][3][1] = cut - 120;
  g.spans[1].shift();
  g.turns[2].generated[0] = g.turns[2].asr[0] + 5;
  const [s] = summarize(d);
  assert.equal(s.missing, 1);
  assert.equal(s.turns[3].interruptMs, null);
  assert.equal(s.turns[3].missed, 0);
  assert.ok(s.turns[2].issues.includes("delayed_tail"));
  assert.ok(s.turns[3].issues.includes("overlap"));
  assert.equal(s.invalid, 3);
});

const { compare } = require("./report.cjs");
const paired = () =>
  structuredClone(require("../../docs/measurements/paired-playback.json"));

test("paired observations preserve the five samples, including the failed fallback", () => {
  const d = paired();
  d.summary = { whole: [], sentence: [] };
  const result = compare(d);
  for (const i of [0, 1]) {
    const a = result.whole[i];
    const b = result.sentence[i];
    assert.deepEqual(
      result.changes[i].requests,
      Array(3).fill([0, 0, 29, 0, 1]).flat(),
    );
    assert.deepEqual(
      [a.invalid, b.invalid, a.requests, b.requests],
      [0, 0, 15, 105],
    );
    for (const s of [a, b]) {
      assert.deepEqual(
        [s.success, s.failed, s.wait.n, s.interrupt.n],
        [12, 3, 12, 3],
      );
      assert.deepEqual(
        [s.falseInterrupt, s.missed, s.early, s.resumed],
        [0, 0, 0, 0],
      );
    }
    for (const t of b.turns.filter((t) => t.sample === "long"))
      assert.ok(t.firstPlayMs < t.generatedMs);
  }
});

test("reject unpaired device, browser, provider, or group count", () => {
  for (const prop of ["browser", "device", "vad", "models"]) {
    const d = paired();
    const c = d.sentence.channels[0];
    c[prop] =
      typeof c[prop] === "object" ? { ...c[prop], changed: true } : "changed";
    assert.throws(() => compare(d), /环境/);
  }
  const d = paired();
  for (const c of d.sentence.channels) c.groups.pop();
  assert.throws(() => compare(d), /组数/);
});

test("a missing segment, early acknowledgement or late first sound invalidates the long turn", () => {
  for (const [kind, issue] of [
    ["audio.segment.end", "segment_order"],
    ["audio.playback", "confirmation"],
    ["late", "late_first_sentence"],
    ["request", "synthesis"],
  ]) {
    const data = paired();
    const group = data.sentence.channels[0].groups[0];
    const turn = group.turns[2];
    const index = group.events.findIndex(
      (e) => e.kind === kind && e.index === 2,
    );
    if (kind === "late") turn.generated[0] = turn.requests[0].at + 30;
    else if (kind === "request") turn.requests[1].matches = false;
    else if (kind === "audio.playback")
      group.events[index].at = group.events.find(
        (e) => e.kind === "audio.segment.end" && e.index === 2,
      ).at;
    else group.events.splice(index, 1);
    const item = compare(data).sentence[0].turns[2];
    assert.ok(item.issues.includes(issue), kind);
    assert.equal(item.waitMs, null);
  }
});

test("unknown interruptions must not be marked ready, failures must include exactly one fallback", () => {
  const data = paired();
  const group = data.sentence.channels[1].groups[0];
  group.events.find((e) => e.result === "unknown").result = "ready";
  group.events.find((e) => e.fallback).fallback = false;
  const turns = compare(data).sentence[1].turns;
  assert.ok(turns[3].issues.includes("interrupted_segment"));
  assert.ok(turns[4].issues.includes("fallback"));
});

test("llm.done cannot split one segment, but a packet after segment.end is invalid", () => {
  const d = paired();
  const g = d.sentence.channels[0].groups[0];
  const start = g.events.findIndex((e) => e.kind === "packet");
  const copy = { ...g.events[start] };
  g.events.splice(start + 1, 0, copy);
  assert.equal(compare(d).sentence[0].invalid, 0);
  const end = g.events.findIndex((e) => e.kind === "audio.segment.end");
  g.events.splice(end + 1, 0, copy);
  assert.ok(compare(d).sentence[0].turns[0].issues.includes("segment_order"));
});
