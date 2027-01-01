// Rebuild every derived field from the capture, including failures. Never
// trust a previously saved summary when reading an observation file.
const assert = require("node:assert/strict");
const {
  audioJitterMs: jitter,
  calibration,
  failedPlayback,
  heldPlayback,
  observeTurn,
  observeWire,
  checkGroup,
} = require("./timing.cjs");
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

const { intact } = require("./evidence.cjs");
const expected = samples.map((_, i) => i);

function analyzeGroup(
  group,
  number,
  synthesis = "whole",
  framed = false,
  traced = false,
  seen = undefined,
  duplex = false,
) {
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
  const barge = events.filter((e) => e.kind === "barge-in");
  const clocks = traced ? calibration(group) : null;
  const groupFaults = traced
    ? checkGroup(group, clocks.browser, samples, seen)
    : [];
  return turns.map((row, i) => {
    const { sample, origin, startFrame, asr } = row;
    const timing = traced
      ? observeTurn(
          row,
          number,
          turns[i + 1]?.uplink ?? group.uplink,
          clocks.core,
          clocks.browser,
          synthesis === "sentence",
        )
      : null;
    const { endpoint, generated, requests } = timing ?? row;
    const next = turns[i + 1]?.startFrame ?? group.frame;
    const incoming = spans[0].filter(([a]) => a >= startFrame && a < next);
    const end = incoming.at(-1)?.[1];
    const interrupt = sample === "interrupt";
    const failure = sample === "failure";
    const split = synthesis === "sentence";
    const long = sample === "long";
    const merged = duplex && split && long;
    const naturalCount = split && long ? 30 : 1;
    const count = merged ? 9 : naturalCount;
    const lastSound = (j) => (merged ? Math.min(29, 4 * j) : j);
    const calls = split && failure ? 2 : count;
    const characters = (j) =>
      merged && j > 0 && j < 8 ? 24 : long ? (split ? 6 : 180) : 4;
    // The fifth reply is a deliberate HTTP 400. Any sound after the
    // interrupted reply stops, through the end of the group, is unexpected.
    const outgoing = spans[1].filter(
      ([a]) => a >= startFrame && (interrupt || a < next),
    );
    const [first, last] = outgoing[0] ?? [];
    const startAt = origin + ms(startFrame);
    const inputEnd = origin + ms(end);
    const playback = origin + ms(first);
    // Origin estimates at adjacent emissions may overlap or leave a hole.
    // Check each onset and published reply against the stimulus cursor.
    // Audio and acknowledgements follow their reply across interruptions.
    const cursorEnd = turns[i + 1]?.cursor ?? events.length;
    const eventTimes = (kind) => {
      if (!traced)
        return events.filter(
          (e) => e.kind === kind && e.at >= startAt && e.at < origin + ms(next),
        );
      if (["barge-in", "asr.result", "llm.done", "error"].includes(kind))
        return events
          .slice(row.cursor, cursorEnd)
          .filter((e) => e.kind === kind);
      return events.filter((e) => e.kind === kind && e.reply === timing.reply);
    };
    const packet = eventTimes("packet")[0]?.at;
    const stages = eventTimes("error").map((e) => e.stage);
    const issues = timing?.faults ?? [];
    const requireValue = (condition, reason) => {
      if (!condition && !issues.includes(reason)) issues.push(reason);
    };
    if (traced) {
      requireValue(
        intact(group.evidence, i, expected, timing, 600),
        "session_evidence",
      );
      requireValue(
        Number.isInteger(row.cursor) &&
          row.cursor >= 0 &&
          row.cursor < cursorEnd &&
          cursorEnd <= events.length &&
          (i > 0 || row.cursor === 0),
        "event_cursor",
      );
      const wire = observeWire(group, i, clocks.core, clocks.browser);
      for (const fault of [...groupFaults, ...wire.faults])
        requireValue(false, fault);
      timing.uncertain += wire.uncertain;
      if (sample === "noise") {
        const [from, through] =
          group.signal?.find(([a]) => a >= startFrame) ?? [];
        requireValue(
          Math.abs(ms(from - startFrame)) < 1 &&
            Math.abs(ms(through - end) - samples[i].backgroundMs) < 1 &&
            through >= last &&
            through < next,
          "background",
        );
      }
      requireValue(timing.input === i + 1, "input_id");
      requireValue(
        Number.isFinite(origin) &&
          Number.isSafeInteger(startFrame) &&
          Number.isSafeInteger(row.uplink) &&
          row.uplink >= 0 &&
          timing.through <= (turns[i + 1]?.uplink ?? group.uplink),
        "observation",
      );
      requireValue(
        timing.onsets === (duplex ? 1 : incoming.length) &&
          eventTimes("barge-in").length === timing.onsets,
        "onset",
      );
      requireValue(
        eventTimes("asr.result")[0]?.reply === timing.reply &&
          eventTimes("asr.result")[0]?.at <= eventTimes("llm.done")[0]?.at &&
          eventTimes("llm.done")[0]?.reply === timing.reply &&
          eventTimes("error").every((e) => e.reply === timing.reply),
        "reply_id",
      );
    }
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
    // Legacy files have only wall timestamps. Never reinterpret them with
    // the calibrated capture's timing or forgive an inversion on replay.
    if (!traced) requireValue(asr.length === 1 && asr[0] >= endpoint[0], "asr");
    requireValue(
      generated.length === 1 &&
        (traced || generated[0] >= asr[0]) &&
        eventTimes("llm.done").length === 1,
      "generation",
    );
    requireValue(
      requests.length === calls &&
        requests.every(
          (r, j) =>
            (traced || r.at >= (split ? asr[0] : generated[0])) &&
            r.characters === characters(j) &&
            (!framed ||
              (r.matches === true &&
                r.ordinal === j + 1 &&
                r.at >= (requests[j - 1]?.at ?? 0) &&
                r.status === (failure ? 400 : 200))),
        ),
      "synthesis",
    );
    if (framed) {
      const accepted = eventTimes("asr.result");
      const id = accepted[0]?.reply;
      const byReply = (kind) =>
        events.filter((e) => e.reply === id && e.kind === kind);
      const packets = byReply("packet");
      const segments = byReply("audio.segment.end");
      const acks = byReply("audio.playback");
      const replies = byReply("audio.reply.end");
      const final = byReply("audio.reply.status").at(-1) ?? replies.at(-1);
      requireValue(
        accepted.length === 1 &&
          Number.isInteger(id) &&
          id > 0 &&
          !byReply("audio.resume").length &&
          !byReply("audio.reply.status").some((e) => e.resumeFrom),
        "reply",
      );
      if (failure) {
        requireValue(
          traced
            ? failedPlayback(events, id, split)
            : !packets.length &&
                !segments.length &&
                !acks.length &&
                replies.length === 1 &&
                final?.result === "failed" &&
                !!final.fallback === split &&
                requests.at(-1)?.at >= generated[0],
          "fallback",
        );
      } else if (interrupt) {
        requireValue(
          traced
            ? heldPlayback(events, id, cursorEnd, true)
            : packets.length >= 1 &&
                packets.every((e) => e.index === 1) &&
                !segments.length &&
                !replies.length &&
                acks.length === 1 &&
                acks[0].index === 1 &&
                acks[0].result === "unknown",
          "interrupted_segment",
        );
      } else {
        // llm.done or an earlier playback acknowledgement can occur between
        // packets from one segment. Only segment.end advances the wire index.
        let next = 1;
        const firstPackets = [];
        const ordered = events.every((e) => {
          if (e.reply !== id) return true;
          if (e.kind === "packet") {
            if (e.index !== next) return false;
            firstPackets[next - 1] ??= e;
          } else if (e.kind === "audio.segment.end") {
            if (e.index !== next || !firstPackets[next - 1]) return false;
            next++;
          }
          return true;
        });
        requireValue(
          ordered &&
            segments.length === count &&
            firstPackets.length === count &&
            segments.every(
              (e, j) =>
                e.index === j + 1 &&
                e.characters === characters(j) &&
                !e.fallback &&
                firstPackets[j]?.index === j + 1 &&
                firstPackets[j].at <= e.at &&
                firstPackets[j].at >= requests[j]?.at - jitter &&
                (j === 0 || firstPackets[j].at >= segments[j - 1].at),
            ),
          "segment_order",
        );
        requireValue(
          acks.length === count &&
            acks.every(
              (e, j) =>
                e.result === "ready" &&
                e.index === j + 1 &&
                e.at >= segments[j]?.at &&
                e.at >= origin + ms(outgoing[lastSound(j)]?.[1]) - jitter,
            ) &&
            replies.length === 1 &&
            final?.result === "ready" &&
            final.confirmed === count &&
            !final.fallback,
          "confirmation",
        );
      }
    }
    if (split && long)
      requireValue(
        playback + jitter < generated[0] && requests[0]?.at < generated[0],
        "late_first_sentence",
      );
    if (!traced && sample === "long")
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
        packet >=
          (traced
            ? eventTimes(split ? "asr.result" : "llm.done")[0]?.at
            : split
              ? asr[0]
              : generated[0]) &&
          playback - packet >= 80 &&
          first > end,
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
          outgoing.length === naturalCount &&
            outgoing.every(([a, b]) => ms(b - a) >= 300 && ms(b - a) < 350),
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
    const firstAck =
      timing &&
      events.find(
        (e) => e.reply === timing.reply && e.kind === "audio.playback",
      )?.at;
    const at = (value) =>
      Number.isFinite(value) ? round(value - origin) : null;
    return {
      group: number,
      sample,
      ok,
      issues,
      errors: stages,
      ...(timing && {
        onsets: timing.onsets,
        notifications: eventTimes("barge-in").length,
        stopped: Number(interruption !== null),
        evidenceOK: !issues.includes("session_evidence"),
        uncertain: timing.uncertain,
        clockErrorMs: timing.errorMs,
        originChangeMs: Math.abs(origin - turns[0].origin),
        recognitionMs: timing.recognitionMs,
        publishMs: timing.publishMs,
        generationMs: timing.generationMs,
        appendToOnsetMs: timing.appendToOnsetMs,
        beforeFirstAck:
          long && Number.isFinite(firstAck)
            ? requests.filter((r) => r.at < firstAck).length
            : null,
      }),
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

function summarize(data, duplex = false) {
  assert.ok(data.schema === 1 || data.schema === 3);
  const traced = data.schema === 3;
  if (traced) assert.equal(data.replyAudio, 1);
  assert.ok(
    data.synthesis === "whole" ||
      (data.synthesis === "sentence" && data.replyAudio === 1),
  );
  assert.equal(data.environment, "loopback");
  assert.deepEqual(data.samples, samples);
  assert.deepEqual(
    data.channels.map((c) => c.mode),
    ["opus", "pcm"],
  );
  const runs = data.channels[0].groups.length;
  assert.ok(runs > 0);
  return data.channels.map(
    ({ mode, groups, device, browser, models, vad, unmatched }) => {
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
      assert.ok(!unmatched, "存在未关联的回环观测");
      if (traced) {
        assert.equal(vad.sample_rate, 16000);
        assert.equal(vad.silence_ms, 600);
      }
      const seen = { requests: new Set(), replies: new Set() };
      const turns = groups.flatMap((g, i) =>
        analyzeGroup(
          g,
          i + 1,
          data.synthesis,
          data.replyAudio === 1,
          traced,
          seen,
          duplex,
        ),
      );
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
        ...(traced && {
          onsets: sum("onsets"),
          notifications: sum("notifications"),
          stopped: sum("stopped"),
          evidenceOK:
            groups.length -
            new Set(turns.filter((t) => !t.evidenceOK).map((t) => t.group))
              .size,
          timeouts: turns.filter((t) => t.issues.includes("timeout")).length,
          uncertain: sum("uncertain"),
          clockError: distribution(turns.map((t) => t.clockErrorMs)),
          originChange: distribution(turns.map((t) => t.originChangeMs)),
          recognition: dist("recognitionMs"),
          publish: dist("publishMs"),
          generation: dist("generationMs"),
          appendToOnset: dist("appendToOnsetMs"),
          beforeFirstAck: dist("beforeFirstAck"),
        }),
        turns,
      };
    },
  );
}
// Require paired inputs, environments and sample counts before subtracting.
function compare(data) {
  assert.ok(data.schema === 2 || data.schema === 4);
  assert.equal(data.whole.schema, data.schema - 1);
  assert.equal(data.sentence.schema, data.schema - 1);
  assert.equal(data.whole.synthesis, "whole");
  assert.equal(data.sentence.synthesis, "sentence");
  assert.equal(data.whole.replyAudio, 1);
  const whole = summarize(data.whole);
  const sentence = summarize(data.sentence);
  const changes = whole.map((s, i) => {
    const { groups, ...a } = data.whole.channels[i];
    const { groups: other, ...b } = data.sentence.channels[i];
    assert.deepEqual(a, b, "成对测量的环境不一致");
    assert.equal(groups.length, other.length, "成对测量的组数不一致");
    return {
      mode: s.mode,
      requests: sentence[i].turns.map(
        (t, j) => t.requests - s.turns[j].requests,
      ),
    };
  });
  return { whole, sentence, changes };
}
module.exports = { summarize, analyzeGroup, distribution, compare };
