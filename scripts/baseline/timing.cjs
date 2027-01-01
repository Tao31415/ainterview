// AudioWorklet frame positions and browser callbacks are only approximately
// aligned. Never use this tolerance for events on the same monotonic clock.
const audioJitterMs = 12;

// An uplink counter is local to one synthetic session. Never attribute an
// arriving marker by wall time, callback order or the currently active row.
function locate(groups, { group, frame }) {
  return groups[group - 1]?.turns.findLast((t) => t.uplink < frame);
}

// Bracket each independent process clock with the harness's monotonic clock.
// Keep the shortest round trip at each end of the run, including both bounds.
async function bracket(read) {
  let best;
  for (let i = 0; i < 6; i++) {
    const before = performance.now();
    const stamp = await read();
    const after = performance.now();
    if (!best || after - before < best[2] - best[0])
      best = [before, stamp, after];
  }
  return best;
}
async function sync(p, state) {
  const core = await bracket(
    () =>
      new Promise((resolve, reject) => {
        const timer = setTimeout(
          () => reject(Error("Core 计时校准超时")),
          2000,
        );
        state.onSync = (stamp) => {
          clearTimeout(timer);
          resolve(stamp);
        };
        state.sync();
      }),
  );
  const browser = await bracket(() => p.evaluate(() => performance.now()));
  return { core, browser };
}

// Translate foreign timestamps to Node milliseconds. The outer envelope of
// both samples includes the observed drift as well as transport uncertainty.
// This does not bound arbitrary scheduling stalls on the audio render thread.
function clock(samples, resolution = 0.001) {
  if (
    samples.length !== 2 ||
    samples.some(
      (s) => s?.length !== 3 || !s.every(Number.isFinite) || s[2] < s[0],
    ) ||
    samples[0][2] >= samples[1][0] ||
    samples[0][1] >= samples[1][1]
  )
    return { valid: false, offset: 0, error: null };
  const lower =
    Math.min(...samples.map(([before, stamp]) => before - stamp)) - resolution;
  const upper =
    Math.max(...samples.map(([, stamp, after]) => after - stamp)) + resolution;
  const error = (upper - lower) / 2;
  return {
    valid: error <= 1,
    offset: (lower + upper) / 2,
    error,
    start: samples[0][1],
    end: samples[1][1],
    fromNode: samples[0][0],
    throughNode: samples[1][2],
  };
}

function calibration(group) {
  const samples = group.sync ?? [];
  const core = clock(samples.map((s) => s.core));
  const browser = clock(
    samples.map((s) => s.browser),
    0.1,
  );
  return { core, browser };
}

// Keep the two local partial orders exact. For each attempt we have both
// Core's dispatch and the provider's receipt, linked by an opaque request ID.
// An overlap of calibrated intervals cannot determine a transport latency.
function observeTurn(row, number, through, core, browser, split = false) {
  const faults = new Set();
  const check = (ok, key) => {
    if (!ok) faults.add(key);
  };
  let uncertain = 0;
  check(core.valid && browser.valid, "clock");
  const stages = (kind) => row.core.filter((e) => e.kind === kind);
  const one = (kind) => {
    const matches = stages(kind);
    check(matches.length === 1, kind);
    return matches[0];
  };
  const endpoint = one("endpoint");
  const recognized = one("recognized");
  const published = one("published");
  const generated = one("generated");
  const reply = published?.reply;
  const dispatch = stages("dispatch");
  const arrivals = [...row.asr, ...row.chat, ...row.requests];
  check(
    row.core.every((e) => e.at >= core.start && e.at <= core.end) &&
      arrivals.every((e) => e.at >= core.fromNode && e.at <= core.throughNode),
    "clock_window",
  );
  const onsets = stages("onset");
  const appends = stages("append");
  const input = endpoint?.input;
  const frame = endpoint?.frame;
  check(
    Number.isSafeInteger(input) &&
      input > 0 &&
      Number.isSafeInteger(frame) &&
      row.uplink < frame &&
      frame <= through &&
      Number.isSafeInteger(reply) &&
      reply > 0 &&
      [...row.core, ...arrivals].every(
        (e) =>
          e.group === number &&
          e.input === input &&
          e.frame === frame &&
          Number.isFinite(e.at),
      ),
    "correlation",
  );
  const stagesBeforeReply = ["append", "onset", "endpoint", "recognized"];
  check(
    row.core.every(
      (e) =>
        e.kind === "dispatch" ||
        (e.id === 0 &&
          (stagesBeforeReply.includes(e.kind)
            ? e.reply === 0
            : ["published", "generated"].includes(e.kind) &&
              e.reply === reply)),
    ),
    "correlation",
  );
  check(
    onsets.length > 0 &&
      appends.length === onsets.length &&
      onsets.every((e, i) => appends[i].at <= e.at && e.at <= endpoint?.at),
    "onset",
  );
  // In sentence mode the producer and consumer can stamp and then write
  // stdout in opposite orders. Validate both causal chains, never sort them.
  const serial = split
    ? row.core.filter((e) => e.kind !== "generated")
    : row.core;
  check(
    serial.every((e, i) => !i || e.at >= serial[i - 1].at),
    "core_order",
  );
  check(
    arrivals.every((e, i) => !i || e.at >= arrivals[i - 1].at),
    "provider_order",
  );
  check(dispatch.length === arrivals.length, "dispatch");
  const compareClocks = (earlier, later, key) => {
    const delta = later - earlier;
    if (!Number.isFinite(delta) || delta < -core.error) faults.add(key);
    else if (delta <= core.error) uncertain++;
  };
  for (const [i, request] of arrivals.entries()) {
    const sent = dispatch[i];
    check(
      Number.isSafeInteger(request.id) &&
        request.id > (arrivals[i - 1]?.id ?? 0) &&
        sent?.id === request.id &&
        sent.reply === request.reply &&
        request.reply === (i === 0 ? 0 : reply),
      "request_id",
    );
    compareClocks(sent?.at + core.offset, request.at, "clock_order");
  }
  check(
    row.asr.length === 1 &&
      endpoint?.at <= dispatch[0]?.at &&
      dispatch[0]?.at <= recognized?.at,
    "asr",
  );
  compareClocks(row.asr[0]?.at, recognized?.at + core.offset, "asr");
  check(
    row.chat.length === 1 &&
      recognized?.at <= published?.at &&
      published?.at <= dispatch[1]?.at &&
      dispatch[1]?.at <= generated?.at &&
      generated?.reply === reply,
    "generation",
  );
  compareClocks(row.chat[0]?.at, generated?.at + core.offset, "generation");
  check(
    row.requests.every(
      (r, i) =>
        dispatch[i + 2]?.at >= (split ? dispatch[1]?.at : generated?.at) &&
        (r.cancelled === undefined ||
          (row.sample === "interrupt" &&
            Number.isFinite(r.cancelled) &&
            r.cancelled >= r.at &&
            r.cancelled <= core.throughNode)),
    ),
    "synthesis",
  );
  if (row.sample === "failure")
    check(dispatch.at(-1)?.at >= generated?.at, "fallback");
  if (row.sample === "long")
    check(generated?.at - dispatch[1]?.at >= 240, "delayed_tail");

  const toBrowser = (event) => event.at + core.offset - browser.offset;
  const duration = (from, to) => (to?.at >= from?.at ? to.at - from.at : null);
  return {
    faults: [...faults],
    uncertain,
    frame,
    through: endpoint?.through,
    input,
    reply,
    endpoint: stages("endpoint").map(toBrowser),
    generated: stages("generated").map(toBrowser),
    requests: row.requests.map((r) => ({
      ...r,
      at: r.at - browser.offset,
      cancelled:
        r.cancelled === undefined ? undefined : r.cancelled - browser.offset,
    })),
    recognitionMs: duration(endpoint, recognized),
    publishMs: duration(recognized, published),
    generationMs: duration(published, generated),
    appendToOnsetMs: duration(appends[0], onsets[0]),
    errorMs:
      core.error === null || browser.error === null
        ? null
        : core.error + browser.error,
    onsets: onsets.length,
  };
}

// Probe event times are browser timestamps, independent of render sample
// positions. Use the clock envelope, not the audio association tolerance.
function observeWire(group, index, core, browser) {
  const faults = new Set();
  const row = group.turns[index];
  const next = group.turns[index + 1];
  const events = group.events.slice(row.cursor, next?.cursor);
  let uncertain = 0;
  const delivered = (sent, event, error) => {
    const delta = event?.at + browser.offset - sent;
    if (!Number.isFinite(delta) || delta < -error) faults.add("wire_order");
    else if (delta <= error) uncertain++;
  };
  const notices = events.filter((e) => e.kind === "barge-in");
  // The probe schedules a future cue at the event cursor. Bound the audio
  // origin even for failed or quiet stimuli. Ignore late status from the
  // preceding reply when matching the first onset to the scheduled cue.
  const ms = (frame) => (frame * 1000) / group.rate;
  const cue = row.origin + ms(row.startFrame);
  const previous = group.events[row.cursor - 1];
  if (
    !(cue >= browser.start && cue <= browser.end) ||
    (previous && previous.at > cue) ||
    (notices.length && notices[0].at < cue - audioJitterMs) ||
    (!next && row.origin + ms(group.frame) > browser.end + audioJitterMs)
  )
    faults.add("clock_window");
  let onset = 0;
  for (const e of row.core) {
    const kind = { published: "asr.result", generated: "llm.done" }[e.kind];
    if (e.kind === "onset" || kind) {
      const event = kind
        ? events.find((item) => item.kind === kind && item.reply === e.reply)
        : notices[onset++];
      delivered(e.at + core.offset, event, core.error + browser.error);
    }
  }
  const segments = new Map();
  for (const [i, r] of row.requests.entries()) {
    const index = (segments.get(r.reply) ?? 0) + 1;
    segments.set(r.reply, index);
    if (r.status === 200) {
      delivered(
        r.at,
        events.find(
          (e) =>
            e.kind === "packet" && e.reply === r.reply && e.index === index,
        ),
        browser.error,
      );
    } else if (i === row.requests.length - 1) {
      // Sentence mode can silently fall back before reporting one failure.
      delivered(
        r.at,
        events.find((e) => e.kind === "error" && e.reply === r.reply),
        browser.error,
      );
    }
  }
  return { faults: [...faults], uncertain, events };
}

// The interrupt fixture leaves the HTTP body open. No segment can finish.
// The UI stops it synchronously on barge-in, before accepting the next reply.
// Use event positions because distinct browser callbacks can have equal times.
function heldPlayback(events, reply, cursor, interrupted) {
  const wire = events.filter((e) => e.reply === reply);
  const packets = wire.filter((e) => e.kind === "packet");
  const audio = wire.filter((e) => e.kind.startsWith("audio."));
  if (!packets.length || packets.some((e) => e.index !== 1)) return false;
  if (!interrupted) return audio.length === 0;
  const [ack] = audio;
  const tail = events.slice(cursor);
  const notice = tail.findIndex((e) => e.kind === "barge-in");
  const accepted = tail.findIndex((e) => e.kind === "asr.result");
  return (
    audio.length === 1 &&
    ack.kind === "audio.playback" &&
    ack.index === 1 &&
    ack.result === "unknown" &&
    notice >= 0 &&
    events.indexOf(packets.at(-1)) < cursor + notice &&
    notice < tail.indexOf(ack) &&
    tail.indexOf(ack) < accepted
  );
}

// A 400 for the final stimulus produces no audio. The wire reports a single
// error followed by the failed attempt, even after a whole-reply fallback.
function failedPlayback(events, reply, fallback) {
  const wire = events.filter((e) => e.reply === reply);
  const [accepted, generated, error, end] = wire;
  return (
    wire.length === 4 &&
    accepted.kind === "asr.result" &&
    generated.kind === "llm.done" &&
    error.kind === "error" &&
    error.stage === "tts" &&
    end.kind === "audio.reply.end" &&
    end.result === "failed" &&
    end.index === 1 &&
    end.confirmed === 0 &&
    (end.fallback ?? false) === fallback
  );
}

// Verify the whole observation window before slicing it by turn. A missing
// pulse or a sound before the first stimulus would otherwise disappear.
function validTracks(group, stimuli) {
  const { spans, signal, turns, frame, rate } = group;
  if (
    !Number.isSafeInteger(frame) ||
    !Number.isSafeInteger(group.uplink) ||
    spans.length !== 2 ||
    turns.length !== stimuli.length ||
    ![...spans, signal].every(
      (track) =>
        Array.isArray(track) &&
        track.every(
          ([a, b], i) =>
            Number.isSafeInteger(a) &&
            Number.isSafeInteger(b) &&
            a >= (track[i - 1]?.[1] ?? turns[0].startFrame) &&
            a < b &&
            b <= frame,
        ),
    )
  )
    return false;

  // Check each voiced interval, including both sides of an internal pause.
  // The lower-threshold track also includes the full seeded noise buffer.
  const voiced = [];
  const nonzero = [];
  for (const [i, { speechMs, backgroundMs }] of stimuli.entries()) {
    const start = turns[i].startFrame;
    let at = start;
    for (const [j, ms] of speechMs.entries()) {
      const end = at + (ms * rate) / 1000;
      if (j % 2 === 0 && ms > 0) {
        voiced.push([at, end]);
        if (!backgroundMs) nonzero.push([at, end]);
      }
      at = end;
    }
    if (backgroundMs) nonzero.push([start, at + (backgroundMs * rate) / 1000]);
  }
  const matches = (track, plan) =>
    track.length === plan.length &&
    track.every(
      ([a, b], i) =>
        Math.abs(a - plan[i][0]) < rate / 1000 &&
        Math.abs(b - plan[i][1]) < rate / 1000,
    );
  return matches(spans[0], voiced) && matches(signal, nonzero);
}

// Request and reply counters are scoped to one Core process (one channel).
// Replaying a previously valid pair of IDs in another row is still invalid.
function checkGroup(
  group,
  browser,
  stimuli,
  seen = { requests: new Set(), replies: new Set() },
) {
  const faults = new Set();
  if (!validTracks(group, stimuli)) faults.add("audio_tracks");
  const replies = new Set();
  for (const row of group.turns) {
    for (const e of row.core) {
      if (e.kind === "dispatch") {
        if (seen.requests.has(e.id)) faults.add("request_id");
        seen.requests.add(e.id);
      }
      if (e.kind === "published") {
        if (seen.replies.has(e.reply)) faults.add("reply_id");
        seen.replies.add(e.reply);
        replies.add(e.reply);
      }
    }
  }
  const wireOK = group.events.every(
    (e, i, events) =>
      Number.isFinite(e.at) &&
      e.at >= browser.start &&
      e.at <= browser.end &&
      (!i || e.at >= events[i - 1].at) &&
      (e.kind === "barge-in" || replies.has(e.reply)),
  );
  if (!wireOK) faults.add("reply_id");
  return [...faults];
}

module.exports = {
  audioJitterMs,
  locate,
  sync,
  clock,
  calibration,
  observeTurn,
  observeWire,
  heldPlayback,
  failedPlayback,
  checkGroup,
};
