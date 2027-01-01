// The original P0 files retain their original contracts. This comparison
// uses its own format and validates both arms from raw observations.
const assert = require("node:assert/strict");
const { profiles, stimuli, analyzeCase } = require("./cases.cjs");
const { summarize, distribution } = require("./report.cjs");
const { audioJitterMs, calibration } = require("./timing.cjs");

const ms = (n) => n / 48;
const seen = () => ({ requests: new Set(), replies: new Set() });

// Cross-check the entire stream, including the unfinished response. There
// is no segment.end for the interrupted segment. In this fixture the player
// must have scheduled every delivered packet before the next stimulus.
function checkSchedule(g) {
  const { wire, scheduled } = g.flow;
  const packets = wire.filter((e) => e.kind === "packet");
  assert.ok(
    packets.length > 0 && scheduled.length === packets.length,
    "收包与排程数量不符",
  );
  let previous = 0;
  const replies = new Set(
    g.turns.flatMap((t) =>
      t.requests.filter((r) => r.status === 200).map((r) => r.reply),
    ),
  );
  const { browser } = calibration(g);
  for (const e of wire) {
    assert.ok(
      Number.isFinite(e.at) &&
        e.at >= browser.start &&
        e.at <= browser.end &&
        e.at >= previous &&
        replies.has(e.reply),
      "流控记录越界或属于其他回复",
    );
    previous = e.at;
  }
  let end = 0;
  for (const [i, [now, at, n]] of scheduled.entries()) {
    assert.ok(
      [now, at, n].every(Number.isSafeInteger) &&
        now >= 0 &&
        now <= at + 128 &&
        at >= end - 1 &&
        n > 0 &&
        n === packets[i].samples &&
        at + n <= g.frame,
      "排程次序或长度不符",
    );
    end = at + n;
  }
}

function protection(g, enabled, kind) {
  const flow = g.flow;
  assert.equal(flow.negotiated, enabled, "协商结果与对照组别不一致");
  const ducks = flow.wire.filter((e) => e.kind === "audio.duck");
  const reduced = flow.reduced.filter(([a, b]) => ms(b - a) >= 12);
  const voice = !kind;
  const expected = enabled && (voice || kind === "tone");
  assert.equal(ducks.length, Number(expected), "降音次数异常");
  assert.equal(reduced.length, Number(expected), "实际降音区间异常");
  if (!expected) return;
  const row = g.turns.at(-1);
  const old = g.turns.at(-2);
  const [a, b] = reduced[0];
  const [from, to] = g.spans[1].at(-1);
  const cue = row.origin + ms(row.startFrame);
  const [duck] = ducks;
  assert.equal(duck.reply, old.requests[0].reply);
  assert.equal(duck.attempt, 1);
  assert.ok(
    duck.at >= cue - audioJitterMs &&
      duck.at <= row.origin + ms(a) + audioJitterMs,
    "降音通知与声音不匹配",
  );
  assert.ok(
    a >= row.startFrame && a >= from && a < b && b <= to + 128,
    "降音越界",
  );
  if (voice) {
    const notice = g.events
      .slice(row.cursor)
      .find((e) => e.kind === "barge-in");
    assert.ok(
      duck.at <= notice?.at && ms(to - b) <= audioJitterMs,
      "确认后未停止旧音",
    );
    const recording = g.evidence.answers.at(-1).audio;
    const wav = row.asr[0].samples;
    // Continuous input has no internal silence. The entire span, including
    // the candidate prefix, must reach the actual ASR upload.
    assert.ok(
      wav === recording.end_sample - recording.start_sample &&
        wav >= 15 * 320 &&
        wav <= 18 * 320,
      "连续发言丢失首帧或与录音不符",
    );
  } else {
    assert.ok(
      ms(b - a) >= 60 && ms(b - a) <= 100 && ms(to - b) > 100,
      "孤立强音后未恢复正常音量",
    );
  }
  return ms(b - a);
}

function longReply(g, enabled) {
  const row = g.turns[2];
  const id = row.requests[0].reply;
  const wire = g.flow.wire.filter((e) => e.reply === id);
  const events = g.events.filter(
    (e) => e.reply === id && e.kind === "audio.playback",
  );
  const [from, to] = [row.startFrame, g.turns[3].startFrame];
  const spans = g.spans[1].filter(([a]) => a >= from && a < to);
  const schedule = g.flow.scheduled.filter(([, a]) => a >= from && a < to);
  let peak = 0;
  let total = 0;
  let last = 0;
  for (const [now, start, length] of schedule) {
    assert.ok(
      [now, start, length].every(Number.isSafeInteger) &&
        now >= 0 &&
        start >= last - 1 &&
        length > 0 &&
        start + length <= to,
      "待播样本异常",
    );
    peak = Math.max(peak, start + length - now);
    last = start + length;
    total += length;
  }
  assert.equal(total, 30 * 21120, "两组应各渲染 30 个 440 ms 自然句");
  assert.equal(spans.length, 30);
  const gaps = spans.slice(1).map(([start], i) => ms(start - spans[i][1]));
  // Each synthetic sentence has a fixed 120 ms lead-in. Allow the same
  // 12 ms render-clock association tolerance as the P0 probe.
  assert.ok(
    gaps.every((gap) => gap >= 120 - audioJitterMs),
    "自然停顿缺失",
  );
  const underruns = gaps.filter((gap) => gap > 120 + audioJitterMs).length;
  let sent = 0;
  let consumed = 0;
  let confirmed = 0;
  let previous = 0;
  let maxWaiting = 0;
  let progress = 0;
  const sizes = enabled ? [1, 4, 4, 4, 4, 4, 4, 4, 1] : Array(30).fill(1);
  const ends = [];
  let time = 0;
  for (const e of wire) {
    assert.ok(Number.isFinite(e.at) && e.at >= time, "流控事件倒序");
    time = e.at;
    switch (e.kind) {
      case "packet":
        assert.ok(
          Number.isInteger(e.index) &&
            (e.index === previous || e.index === previous + 1) &&
            e.index > confirmed,
        );
        assert.ok(Number.isSafeInteger(e.samples) && e.samples > 0);
        if (enabled)
          assert.ok(
            e.index <= confirmed + 2 && e.samples <= 960,
            "分段或单包超出窗口",
          );
        sent += e.samples;
        ends[e.index - 1] = sent;
        previous = e.index;
        break;
      case "audio.progress":
        assert.ok(
          enabled &&
            e.attempt === 1 &&
            Number.isSafeInteger(e.samples) &&
            e.samples > progress &&
            e.samples <= sent,
          "播放进度越界",
        );
        progress = e.samples;
        consumed = Math.max(consumed, progress);
        break;
      case "audio.playback":
        assert.ok(
          e.index === confirmed + 1 &&
            e.index <= previous &&
            events[confirmed]?.index === e.index &&
            events[confirmed].at >= e.at &&
            events[confirmed].at - e.at < audioJitterMs,
          "回执不连续",
        );
        consumed = Math.max(consumed, ends[confirmed++]);
        break;
      default:
        assert.fail("长回复中有意外事件");
    }
    maxWaiting = Math.max(maxWaiting, sent - consumed);
  }
  assert.equal(confirmed, sizes.length);
  assert.equal(sent, total);
  assert.ok(
    sizes.every((size, i) => ends[i] - (ends[i - 1] ?? 0) === size * 21120),
    "分段样本数量错误",
  );
  const { browser } = calibration(g);
  if (enabled) {
    assert.ok(
      progress > 0 && maxWaiting <= 48000 && peak <= 48000 + 128,
      "未播音频超过一秒",
    );
    for (const [i, request] of row.requests.entries()) {
      if (i >= 2)
        assert.ok(
          request.at >= events[i - 2].at + browser.offset - browser.error,
          "过早请求下一段",
        );
    }
  }
  return { peakMs: ms(peak), maxWaitingMs: ms(maxWaiting), underruns };
}

function reviewArm(arm, enabled, runs) {
  const { sentence, whole } = arm;
  const { cases, silence } = profiles[0];
  assert.equal(whole.schema, "cases");
  assert.equal(whole.synthesis, "whole");
  assert.equal(whole.replyAudio, 1);
  assert.equal(whole.environment, "loopback");
  assert.deepEqual(whole.samples, cases.map(stimuli));
  assert.equal(whole.duplex, enabled);
  assert.equal(sentence.duplex, enabled);
  assert.equal(sentence.synthesis, "sentence");
  assert.equal(sentence.schema, 3);
  assert.equal(whole.channels.length, 2);
  const stats = summarize(sentence, enabled);
  return stats.map((s, index) => {
    const { groups, ...env } = sentence.channels[index];
    const { groups: controls, ...other } = whole.channels[index];
    assert.deepEqual(env, other, "同一通道环境不一致");
    assert.equal(groups.length, runs);
    assert.equal(controls.length, runs * cases.length);
    const faults = s.turns
      .filter((t) => t.issues.length)
      .map((t) => [t.group, t.sample, ...t.issues]);
    assert.deepEqual(
      faults,
      [],
      `${s.mode} 配对异常 ${JSON.stringify(faults)}`,
    );
    assert.ok(
      s.success === 4 * runs &&
        s.failed === runs &&
        s.stopped === runs &&
        s.evidenceOK === runs &&
        !s.missing &&
        !s.timeouts,
    );
    const long = groups.map((g) => {
      checkSchedule(g);
      protection(g, enabled);
      return longReply(g, enabled);
    });
    const scope = seen();
    const attenuation = [];
    let cancelled = 0;
    let uncertain = s.uncertain;
    let evidenceCount = runs * 5;
    controls.forEach((g, i) => {
      assert.equal(g.name, cases[i % cases.length]);
      const r = analyzeCase(g, i + 1, silence, scope, enabled);
      assert.deepEqual(
        r.issues,
        [],
        `${s.mode} ${g.name} ${r.issues.join(",")}`,
      );
      uncertain += r.uncertain;
      evidenceCount += g.evidence.answers.length;
      checkSchedule(g);
      const duration = protection(g, enabled, g.name);
      if (duration) attenuation.push(duration);
      if (g.name === "tone" && r.aborted) cancelled++;
    });
    const turns = s.turns.filter((t) => t.sample === "long");
    const before = turns.map((t) => t.beforeFirstAck);
    assert.ok(
      before.every((n) => n > 0 && (!enabled || n <= 2)),
      "首个回执前请求过多",
    );
    return {
      mode: s.mode,
      enabled,
      runs,
      verifiedSessions: groups.length + controls.length,
      verifiedAnswers: evidenceCount,
      overlappingClockIntervals: uncertain,
      successful: s.success,
      expectedFailures: s.failed,
      pulseCancellations: cancelled,
      attenuationMs: distribution(attenuation),
      notifications: s.notifications,
      stops: s.stopped,
      stopMs: s.interrupt,
      waitMs: s.wait,
      requests: turns.map((t) => t.requests),
      beforeFirstAck: before,
      peakQueuedMs: distribution(long.map((l) => l.peakMs)),
      maxWaitingMs: Math.max(...long.map((l) => l.maxWaitingMs)),
      underruns: long.reduce((n, l) => n + l.underruns, 0),
    };
  });
}

function reviewDuplex(data) {
  assert.equal(data.schema, "duplex-1");
  assert.ok(Number.isSafeInteger(data.runs) && data.runs > 0);
  const control = reviewArm(data.control, false, data.runs);
  const enabled = reviewArm(data.enabled, true, data.runs);
  for (const [i, result] of enabled.entries()) {
    const { groups: before, ...a } = data.control.sentence.channels[i];
    const { groups: after, ...b } = data.enabled.sentence.channels[i];
    assert.deepEqual(a, b, "对照组与新版环境不一致");
    assert.equal(after.length, before.length);
    const prior = control[i];
    assert.ok(
      result.requests.every((n, j) => n < prior.requests[j]) &&
        result.peakQueuedMs.p95 < prior.peakQueuedMs.p95 &&
        result.underruns <= prior.underruns,
      "请求或积压没有减少，或新增句间欠载",
    );
  }
  return [...control, ...enabled];
}
module.exports = { reviewDuplex, longReply, protection, checkSchedule };
