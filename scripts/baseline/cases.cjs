// Known counterexamples, never samples in the paired latency distributions.
const assert = require("node:assert/strict");
const { intact } = require("./evidence.cjs");
const { samples } = require("./provider.cjs");
const {
  audioJitterMs,
  calibration,
  checkGroup,
  failedPlayback,
  heldPlayback,
  observeTurn,
  observeWire,
} = require("./timing.cjs");

const profiles = [
  { silence: 600, cases: ["pause220", "pause420", "quiet", "tone"] },
  { silence: 360, cases: ["pause220", "pause420"] },
];

function stimuli(name) {
  if (name === "quiet" || name === "tone") {
    const quiet = name === "quiet";
    return [
      samples[3],
      {
        ...samples[4],
        speechMs: [quiet ? 0 : 20],
        backgroundMs: quiet ? 20 : 0,
      },
    ];
  }
  return [
    { ...samples[0], speechMs: [180, name === "pause420" ? 420 : 220, 180] },
  ];
}

function analyzeCase(g, group, silence, seen, duplex = false) {
  const { core, browser } = calibration(g);
  const [first, second] = g.turns;
  const inputs = stimuli(g.name);
  const issues = checkGroup(g, browser, inputs, seen);
  const check = (condition, reason) => {
    if (!condition && !issues.includes(reason)) issues.push(reason);
  };
  const ms = (frame) => (frame * 1000) / g.rate;
  check(core.valid && browser.valid, "clock");
  check(g.rate === 48000 && !g.turns.some((t) => t.timeout), "observation");
  const strong = g.name === "tone";
  const interrupt = strong && !duplex;
  const expected = second
    ? interrupt
      ? [3, 4]
      : [3]
    : silence === 360 && g.name === "pause420"
      ? [0, 0]
      : [0];
  const markers = g.turns.flatMap((t) =>
    t.core.filter((e) => e.kind === "endpoint"),
  );
  check(
    markers.length === expected.length &&
      expected.every((_, i) =>
        intact(g.evidence, i, expected, markers[i], silence),
      ),
    "session_evidence",
  );
  check(g.turns.length === inputs.length, "turn_count");
  check(
    Number.isFinite(g.windowEnd) &&
      g.windowEnd >= core.fromNode &&
      g.windowEnd <= g.sync?.[1]?.core?.[0],
    "clock_window",
  );
  let uncertain = 0;
  for (const [i, row] of g.turns.entries()) {
    const through = g.turns[i + 1]?.uplink ?? g.uplink;
    const cursorEnd = g.turns[i + 1]?.cursor ?? g.events.length;
    const wire = observeWire(g, i, core, browser);
    const { events } = wire;
    for (const fault of wire.faults) check(false, fault);
    uncertain += wire.uncertain;
    const notices = events.filter((e) => e.kind === "barge-in");
    const onsets = row.core.filter((e) => e.kind === "onset");
    check(
      row.sample === inputs[i]?.name &&
        Number.isFinite(row.origin) &&
        Number.isSafeInteger(row.startFrame) &&
        Number.isSafeInteger(row.uplink) &&
        row.uplink >= 0 &&
        row.uplink < through &&
        Number.isSafeInteger(row.cursor) &&
        (i > 0 || row.cursor === 0) &&
        row.cursor <= cursorEnd &&
        cursorEnd <= g.events.length,
      "observation",
    );
    check(notices.length === onsets.length, "onset");
    // A single pause stimulus may produce two reserved inputs. The quiet
    // follow-up should produce none. Validate each chain independently.
    const ids = second
      ? i < expected.length
        ? [i + 1]
        : []
      : expected.map((_, j) => j + 1);
    check(
      [...row.core, ...row.asr, ...row.chat, ...row.requests].every(
        (e) =>
          ids.includes(e.input) &&
          e.at <=
            g.windowEnd + (row.core.includes(e) ? core.error - core.offset : 0),
      ),
      "correlation",
    );
    for (const id of ids) {
      const select = (list) => list.filter((e) => e.input === id);
      const requests = select(row.requests);
      const chain = {
        ...row,
        core: select(row.core),
        asr: select(row.asr),
        chat: select(row.chat),
        // The harness ends the quiet session with its HTTP body still open.
        requests: requests.map((r) =>
          second && !interrupt && r.cancelled > g.windowEnd
            ? { ...r, cancelled: undefined }
            : r,
        ),
      };
      const timing = observeTurn(chain, group, through, core, browser);
      for (const fault of timing.faults) check(false, fault);
      uncertain += timing.uncertain;
      check(timing.input === id && timing.through <= through, "input_id");
      check(
        timing.onsets === (!second && ids.length === 1 && !duplex ? 2 : 1),
        "onset",
      );
      const byKind = (kind) =>
        events.filter((e) => e.kind === kind && e.reply === timing.reply);
      const accepted = byKind("asr.result");
      const done = byKind("llm.done");
      check(
        accepted.length === 1 &&
          done.length === 1 &&
          accepted[0].at <= done[0].at,
        "reply_id",
      );
      const failure = row.sample === "failure";
      const r = requests[0];
      check(
        requests.length === 1 &&
          r.matches === true &&
          r.characters === 4 &&
          r.ordinal === row.requests.indexOf(r) + 1 &&
          r.status === (failure ? 400 : 200) &&
          (row.sample === "interrupt" || r.cancelled === undefined),
        "synthesis",
      );
      check(
        byKind("error").length === Number(failure) &&
          (failure ? !byKind("packet").length : byKind("packet").length > 0),
        "provider",
      );
    }
  }
  const endpoints = (r) => r.core.filter((e) => e.kind === "endpoint");
  const notices = g.events.filter((e) => e.kind === "barge-in").length;
  const result = {
    group,
    name: g.name,
    notices,
    issues,
    uncertain,
    clockErrorMs:
      core.valid && browser.valid ? core.error + browser.error : null,
  };
  const [input, output] = g.spans;
  if (!second) {
    const gap = g.name === "pause420" ? 420 : 220;
    const cut = silence === 360 && gap === 420;
    const end = input.at(-1)?.[1];
    const delta = endpoints(first).map(
      (e) => e.at + core.offset - browser.offset - first.origin - ms(end),
    );
    const early = delta.filter((d) => d < 0).length;
    check(
      input.length === 2 &&
        Math.abs(ms(input[1][0] - input[0][1]) - gap) < 10 &&
        Math.abs(ms(end - first.startFrame) - 360 - gap) < 10,
      "stimulus",
    );
    check(
      ms(g.frame - end) >= 1500 && notices === (duplex && !cut ? 1 : 2),
      "observation",
    );
    // A premature endpoint can start an earlier reply which is interrupted
    // by the second tone. Only the final reply must play to completion.
    const reply = first.core.find(
      (e) => e.kind === "published" && e.input === expected.length,
    )?.reply;
    const final = g.events.filter((e) => e.reply === reply);
    const packet = final.find((e) => e.kind === "packet");
    const acks = final.filter((e) => e.kind === "audio.playback");
    const [begin, stop] = output.at(-1) ?? [];
    check(
      begin > end &&
        first.origin + ms(begin) - packet?.at >= 80 &&
        ms(stop - begin) >= 300 &&
        ms(stop - begin) < 350 &&
        output.length <= expected.length,
      "render",
    );
    check(
      acks.length === 1 &&
        acks[0].index === 1 &&
        acks[0].result === "ready" &&
        acks[0].at >= first.origin + ms(stop) - audioJitterMs,
      "confirmation",
    );
    check(
      early === Number(cut) &&
        delta.length === (cut ? 2 : 1) &&
        delta.at(-1) >= 0,
      "endpoint",
    );
    check(
      first.asr.length === delta.length &&
        first.asr.every(
          (a, i) =>
            a.input === i + 1 &&
            endpoints(first)[i]?.input === a.input &&
            endpoints(first)[i]?.at <=
              first.core.find((e) => e.id === a.id)?.at,
        ),
      "asr",
    );
    return {
      ...result,
      early,
      asr: first.asr.length,
      endpointAfterEndMs: delta,
    };
  }
  const [signalStart, signalEnd] = g.signal?.[1] ?? [];
  check(
    g.signal?.length === 2 &&
      Math.abs(ms(signalEnd - signalStart) - 20) < 1 &&
      Math.abs(ms(signalStart - second.startFrame)) < 1,
    "pulse",
  );
  const [begin, stop] = output[0] ?? [];
  const onset = input[1]?.[0];
  const reply = first.requests[0]?.reply;
  const packet = g.events.find((e) => e.kind === "packet" && e.reply === reply);
  check(
    heldPlayback(g.events, reply, second.cursor, interrupt),
    "interrupted_segment",
  );
  // Both controls start with the same held response and 120 ms of silence.
  // A pulse outside that sound cannot tell us whether it interrupted playback.
  check(
    begin > input[0]?.[1] &&
      first.origin + ms(begin) - packet?.at >= 80 &&
      signalStart <= stop,
    "render",
  );
  const cancelled = first.requests[0]?.cancelled;
  // Ending the test session also closes a held HTTP body. That close is
  // outside the observation window and is not a user interruption.
  const aborted = Number.isFinite(cancelled) && cancelled <= g.windowEnd;
  const duration = ms(stop - begin);
  check(
    Number.isFinite(g.windowEnd) &&
      first.asr.length === 1 &&
      first.requests.length === 1 &&
      first.requests[0].status === 200 &&
      first.requests[0].tailSilenceMs === 20 &&
      input.length === (strong ? 2 : 1) &&
      ms(second.startFrame - begin) >= 160 &&
      ms(g.frame - second.startFrame) >= 1900,
    "stimulus",
  );
  check(output.length === 1 && notices === (interrupt ? 2 : 1), "observation");
  check(
    aborted === interrupt &&
      second.asr.length === Number(interrupt) &&
      endpoints(second).length === Number(interrupt),
    "cancellation",
  );
  if (interrupt) {
    const notice = g.events
      .slice(second.cursor)
      .find((e) => e.kind === "barge-in");
    check(
      Math.abs(ms(input[1]?.[1] - onset) - 20) < 1 &&
        Math.abs(ms(onset - second.startFrame)) < 1,
      "tone",
    );
    check(
      begin < onset &&
        stop >= onset &&
        duration < 1580 &&
        notice?.at <= second.origin + ms(stop) + audioJitterMs &&
        cancelled - browser.offset >= second.origin + ms(onset) - audioJitterMs,
      "interruption",
    );
    check(
      second.requests.length === 1 &&
        second.requests[0].status === 400 &&
        failedPlayback(g.events, second.requests[0].reply, false),
      "failure_control",
    );
  } else
    check(
      duration >= 1580 &&
        duration <= 1620 &&
        stop < g.frame &&
        signalEnd <= stop &&
        second.requests.length === 0,
      "natural_end",
    );
  return {
    ...result,
    aborted,
    asr: second.asr.length,
    oldAudioMs: duration,
    stopMs: interrupt ? ms(stop - onset) : null,
  };
}

function reviewCases(data) {
  assert.equal(data.schema, "loopback-cases-1");
  assert.ok(Number.isSafeInteger(data.runs) && data.runs > 0);
  assert.equal(data.captures.length, profiles.length);
  return data.captures.flatMap(
    (
      { schema, channels, samples: input, synthesis, environment, replyAudio },
      i,
    ) => {
      const { silence, cases } = profiles[i];
      assert.equal(schema, "cases");
      assert.equal(replyAudio, 1);
      assert.deepEqual(input, cases.map(stimuli));
      assert.equal(synthesis, "whole");
      assert.equal(environment, "loopback");
      assert.deepEqual(
        channels.map((c) => c.mode),
        ["opus", "pcm"],
      );
      return channels.map(
        ({ mode, groups, vad, unmatched, device, browser, models }, index) => {
          const control = data.captures[0].channels[index];
          assert.ok(
            device && browser && models?.llm && models.asr && models.tts,
            "反例环境信息不完整",
          );
          assert.deepEqual(
            [device, browser, models, vad],
            [
              control.device,
              control.browser,
              control.models,
              { ...control.vad, silence_ms: silence },
            ],
            "反例的对照环境不一致",
          );
          assert.ok(!unmatched && vad.silence_ms === silence);
          assert.equal(groups.length, cases.length * data.runs);
          assert.ok(groups.every((g, j) => g.name === cases[j % cases.length]));
          assert.equal(vad.sample_rate, 16000);
          const seen = { requests: new Set(), replies: new Set() };
          const results = groups.map((g, j) =>
            analyzeCase(g, j + 1, silence, seen),
          );
          return {
            mode,
            silence,
            results,
            invalid: results.filter((r) => r.issues.length).length,
          };
        },
      );
    },
  );
}
module.exports = { profiles, stimuli, reviewCases, analyzeCase };
