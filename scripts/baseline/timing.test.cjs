const assert = require("node:assert/strict");
const test = require("node:test");
const { analyzeGroup } = require("./report.cjs");
const { mark } = require("./provider.cjs");
const { clock, observeTurn, locate } = require("./timing.cjs");

test("legacy ASR inversions of even eleven microseconds are still failures", () => {
  const g = structuredClone(
    require("../../docs/measurements/paired-playback.json").sentence.channels[0]
      .groups[0],
  );
  const t = g.turns[1];
  t.asr[0] = t.endpoint[0] - 0.011;
  const r = analyzeGroup(g, 1, "sentence", true)[1];
  assert.deepEqual(r.issues, ["asr"]);
  assert.equal(r.waitMs, null);
});

test("late Core output and provider calls belong to the original input, including a second endpoint", () => {
  const first = { uplink: 10, core: [] };
  const next = { uplink: 100, core: [] };
  const groups = [
    { turns: [first, next] },
    { turns: [{ uplink: 10, core: [] }] },
  ];
  const state = { groups };
  for (const input of [1, 2]) {
    const key = { group: 1, input, frame: input * 20 };
    mark(
      state,
      `trace ${JSON.stringify({ ...key, kind: "endpoint", at: 12 })}`,
    );
    assert.equal(locate(groups, key), first);
  }
  assert.equal(first.core.length, 2);
  assert.equal(next.core.length, 0);
  assert.equal(locate(groups, { group: 1, frame: 101 }), next);
  assert.equal(locate(groups, { group: 3, frame: 101 }), undefined);
});

test("calibration reports interval and drift instead of hiding a clock step", () => {
  assert.equal(
    clock([
      [10, 100, 10.2],
      [110, 200, 110.2],
    ]).valid,
    true,
  );
  assert.equal(
    clock([
      [10, 100, 10.2],
      [110, 205, 110.2],
    ]).valid,
    false,
  );
  assert.equal(
    clock([
      [10, 100, 9],
      [110, 200, 110.2],
    ]).valid,
    false,
  );
});

function example() {
  const key = { group: 1, input: 1, frame: 12 };
  const stage = (kind, at, reply = 0, id = 0) => ({
    ...key,
    kind,
    at,
    reply,
    id,
  });
  const arrival = (id, at, reply = 3) => ({ ...key, id, at, reply });
  return {
    sample: "noise",
    uplink: 10,
    core: [
      stage("append", 49),
      stage("onset", 50),
      stage("endpoint", 100),
      stage("dispatch", 100.01, 0, 1),
      stage("recognized", 101),
      stage("published", 102, 3),
      stage("dispatch", 102.1, 3, 2),
      stage("generated", 103, 3),
      stage("dispatch", 103.1, 3, 3),
    ],
    asr: [arrival(1, 100.02, 0)],
    chat: [arrival(2, 102.2)],
    requests: [arrival(3, 103.2)],
  };
}
const windowBounds = { start: 0, end: 200, fromNode: 0, throughNode: 200 };
const replay = (row) =>
  observeTurn(
    row,
    1,
    100,
    { ...windowBounds, offset: 0.04, error: 0.06, valid: true },
    { offset: 0, error: 0.1, valid: true },
  );
test("causal evidence resolves overlapping clocks but never excuses an inverted local dispatch", () => {
  const r = replay(example());
  assert.deepEqual(r.faults, []);
  assert.ok(r.uncertain > 0);
  assert.equal(r.recognitionMs, 1);
  const bad = example();
  bad.core[3].at = 99.999;
  assert.ok(replay(bad).faults.includes("asr"));
});
test("a disjoint reverse clock interval, reordered requests or foreign correlation IDs fail", () => {
  for (const mutate of [
    (r) => {
      r.asr[0].at = 95;
    },
    (r) => {
      r.asr[0].id = 2;
    },
    (r) => {
      r.requests[0].reply = 9;
    },
    (r) => {
      r.chat[0].input = 7;
    },
    (r) => {
      r.requests[0].at = r.chat[0].at - 0.001;
    },
    (r) => {
      r.core.pop();
    },
  ]) {
    const row = example();
    mutate(row);
    assert.ok(replay(row).faults.length);
  }
});

test("sentence completion and synthesis can write markers concurrently but neither can precede generation start", () => {
  const r = example();
  // A later dispatch can finish writing to stdout before the generation goroutine.
  const generated = r.core.splice(-2, 1)[0];
  r.core.push(generated);
  const sentence = () =>
    observeTurn(
      r,
      1,
      100,
      { ...windowBounds, offset: 0, error: 0.001, valid: true },
      { offset: 0, error: 0.1, valid: true },
      true,
    );
  assert.deepEqual(sentence().faults, []);
  assert.ok(replay(r).faults.includes("core_order"));
  generated.at = 102;
  assert.ok(sentence().faults.includes("generation"));
});

// Reuse the checked-in render spans and wire order. Add synthetic monotonic
// clocks and request identities, never fabricate these for legacy CLI input.
function fixture() {
  const g = structuredClone(
    require("../../docs/measurements/paired-playback.json").whole.channels[0]
      .groups[0],
  );
  const start = g.turns[0].origin - 100;
  g.sync = [start, start + 20000].map((t) => ({
    core: [t, t, t],
    browser: [t, t, t],
  }));
  g.evidence = {
    original: true,
    complete: true,
    pending: 0,
    answers: [],
    review: [],
    scored: [],
    questions: [{ question: 0, answers: [] }],
  };
  let id = 0;
  for (const [i, row] of g.turns.entries()) {
    const key = { group: 1, input: i + 1, frame: 20 + i * 100 };
    const reply = g.events.filter((e) => e.kind === "asr.result")[i].reply;
    row.uplink = key.frame - 3;
    row.cursor = g.events.findIndex(
      (e) =>
        e.kind === "barge-in" && e.at >= row.origin + row.startFrame / 48 - 12,
    );
    const slice = g.events.slice(row.cursor);
    slice.find((e) => e.kind === "llm.done").reply = reply;
    if (i === 4) slice.find((e) => e.kind === "error").reply = reply;
    row.core = [];
    const stage = (kind, at, reply = 0, id = 0) =>
      row.core.push({ ...key, kind, at, reply, id });
    const request = (at, reply) => {
      stage("dispatch", at - 0.1, reply, ++id);
      return { ...key, id, reply, at };
    };
    for (const e of slice.slice(0, i === 0 ? 2 : 1)) {
      stage("append", e.at - 1);
      stage("onset", e.at - 0.9);
    }
    const [asr] = row.asr;
    stage("endpoint", row.endpoint[0]);
    // 30 frames of endpoint silence follow the last voiced frame.
    row.core.at(-1).through = key.frame - 1 + (i === 0 ? 30 : 17) + 30;
    row.asr = [request(asr, 0)];
    stage("recognized", asr + 0.2);
    stage("published", asr + 0.3, reply);
    row.chat = [request(asr + 0.6, reply)];
    stage("generated", row.generated[0], reply);
    Object.assign(row.requests[0], request(row.requests[0].at, reply));
    const start_sample = (key.frame - 1) * 320;
    g.evidence.answers.push({
      sample: i,
      audio: {
        status: "ready",
        sample_rate: 16000,
        start_sample,
        end_sample: start_sample + (i === 0 ? 30 : 17) * 320,
      },
    });
    g.evidence.review.push({
      answer: i,
      voice: true,
      state: "assigned",
      question: 0,
    });
    g.evidence.scored.push(i);
    g.evidence.questions[0].answers.push(i);
  }
  // The original fixture started the next signal before the entire noise
  // tail finished. Leave 100 ms more room in this synthetic sample timeline.
  for (const row of g.turns.slice(2)) {
    row.startFrame += 4800;
    row.origin -= 100;
  }
  for (const span of [...g.spans[0].slice(3), ...g.spans[1].slice(2)]) {
    span[0] += 4800;
    span[1] += 4800;
  }
  g.frame += 4800;
  g.signal = structuredClone(g.spans[0]);
  g.signal[2][1] = g.turns[1].startFrame + 1770 * 48;
  g.uplink = 500;
  return g;
}
const measured = (g) => analyzeGroup(g, 1, "whole", true, true);
test("clock overlap at an input boundary cannot duplicate a notification or manufacture an audible stop", () => {
  const g = fixture();
  const row = g.turns[1];
  // The callback arrived a fraction before the estimated start. Its
  // stimulus cursor and the corresponding onset still agree.
  g.events[row.cursor].at = row.origin + row.startFrame / 48 - 0.3;
  row.core[0].at = g.events[row.cursor].at - 1;
  row.core[1].at = g.events[row.cursor].at - 0.1;
  const turns = measured(g);
  assert.deepEqual(
    turns.map((t) => t.issues),
    [[], [], [], [], []],
  );
  assert.deepEqual(
    turns.map((t) => t.notifications),
    [2, 1, 1, 1, 1],
  );
  assert.deepEqual(
    turns.map((t) => t.stopped),
    [0, 0, 0, 1, 0],
  );
  assert.equal(turns[4].ok, false);
  assert.equal(turns[4].waitMs, null);
  assert.equal(turns[2].beforeFirstAck, 1);
});
test("reject stale score evidence, missing tail, shifted audio, stray IDs and post-session cancellation", () => {
  for (const [reason, change] of [
    [
      "session_evidence",
      (g) => {
        g.evidence.original = false;
      },
    ],
    [
      "session_evidence",
      (g) => {
        g.evidence.complete = false;
      },
    ],
    [
      "session_evidence",
      (g) => {
        g.evidence.scored.pop();
      },
    ],
    [
      "session_evidence",
      (g) => {
        g.evidence.answers[0].audio.start_sample++;
      },
    ],
    [
      "session_evidence",
      (g) => {
        g.evidence.questions[0].answers.reverse();
      },
    ],
    [
      "event_cursor",
      (g) => {
        g.turns[1].cursor = 0;
      },
    ],
    [
      "reply_id",
      (g) => {
        g.events.find((e) => e.kind === "llm.done").reply = 99;
      },
    ],
    [
      "synthesis",
      (g) => {
        g.turns[3].requests[0].cancelled = g.sync[1].core[2] + 1;
      },
    ],
    [
      "clock",
      (g) => {
        g.sync[1].core[1] += 5;
      },
    ],
  ]) {
    const g = fixture();
    change(g);
    const failed = measured(g).find((t) => t.issues.includes(reason));
    assert.ok(failed, reason);
    assert.equal(failed.waitMs, null);
  }
});

test("recordings end on the last voiced frame, excluding endpoint silence", () => {
  const g = fixture();
  // Preserve a nonempty, frame-aligned interval and only lose the last frame.
  g.evidence.answers[4].audio.end_sample -= 320;
  assert.ok(measured(g)[4].issues.includes("session_evidence"));
});

test("a request ID cannot be reused across turns, or attached to an unrelated stage", () => {
  const g = fixture();
  const row = g.turns[1];
  row.asr[0].id = 1;
  row.core.find((e) => e.kind === "dispatch").id = 1;
  assert.ok(measured(g).some((t) => t.issues.includes("request_id")));
  const other = fixture();
  other.turns[1].core.find((e) => e.kind === "recognized").reply = 7;
  assert.ok(measured(other)[1].issues.includes("correlation"));
});

function pauseCase() {
  const g = fixture();
  const [first, next] = g.turns;
  g.turns = [first];
  g.uplink = next.uplink;
  g.events = g.events.slice(0, next.cursor);
  g.spans = [g.spans[0].slice(0, 2), g.spans[1].slice(0, 1)];
  g.signal.length = 2;
  g.name = "pause220";
  g.windowEnd = g.events.at(-1).at + 1000;
  g.frame = first.startFrame + 48000 * 2.4;
  for (const key of ["answers", "review", "scored"]) g.evidence[key].length = 1;
  g.evidence.questions[0].answers.length = 1;
  return g;
}

test("counterexamples require the same causal evidence as paired observations", () => {
  const { analyzeCase } = require("./cases.cjs");
  const check = (g) => analyzeCase(g, 1, 600).issues;
  assert.deepEqual(check(pauseCase()), []);
  for (const mutate of [
    (g) => {
      g.turns[0].core = g.turns[0].core.filter((e) => e.kind !== "onset");
    },
    (g) => {
      g.events.find((e) => e.kind === "asr.result").reply = 888;
    },
    (g) => {
      g.events = g.events.filter((e) => e.kind !== "asr.result");
    },
    (g) => {
      g.turns[0].core = g.turns[0].core.filter((e) => e.kind !== "generated");
    },
    (g) => {
      g.turns[0].requests[0].matches = false;
    },
    (g) => {
      g.evidence.answers[0].audio.end_sample--;
    },
    (g) => {
      g.turns[0].chat[0].at = g.turns[0].asr[0].at - 1;
    },
  ]) {
    const g = pauseCase();
    mutate(g);
    assert.ok(check(g).length, String(mutate));
  }
});

test("background sound must cover playback and finish before the long stimulus", () => {
  const g = fixture();
  assert.deepEqual(measured(g)[1].issues, []);
  g.signal[2][1] = g.spans[0][2][1];
  assert.ok(measured(g)[1].issues.includes("background"));
  g.signal[2][1] = g.turns[2].startFrame + 240;
  assert.ok(measured(g)[1].issues.includes("background"));
  g.signal[2][1] = g.turns[1].startFrame + 1770 * 48;
  g.turns[2].startFrame = g.signal[2][1] - 1;
  assert.ok(measured(g)[1].issues.includes("background"));
});

test("browser delivery cannot precede its source outside the calibrated interval", () => {
  const g = fixture();
  const published = g.turns[0].core.find((e) => e.kind === "published");
  const received = g.events.find((e) => e.kind === "asr.result");
  received.at = published.at - 0.05;
  assert.deepEqual(measured(g)[0].issues, []);
  assert.ok(measured(g)[0].uncertain > 0);
  received.at = published.at - 1;
  assert.ok(measured(g)[0].issues.includes("wire_order"));
});

test("calibrated tracks require ordered sample ranges and every scheduled pulse", () => {
  for (const mutate of [
    (g) => {
      g.spans[0][0][1] = g.spans[0][0][0] - 1;
    },
    (g) => {
      // Keep the total stimulus length while shortening just the first tone.
      g.spans[0][0][1] -= 4800;
      g.signal[0][1] -= 4800;
    },
    (g) => g.spans[1].unshift([1, 200]),
    (g) => g.signal.shift(),
    (g) => g.signal.push([g.frame, g.frame + 1]),
    (g) => {
      g.spans[1][0][0] += 0.5;
    },
  ]) {
    const g = fixture();
    mutate(g);
    assert.ok(
      measured(g).some((t) => t.issues.length),
      String(mutate),
    );
  }
});

test("a successful uninterrupted reply cannot include an HTTP cancellation", () => {
  const g = fixture();
  const r = g.turns[0].requests[0];
  r.cancelled = r.at + 0.01;
  assert.ok(measured(g)[0].issues.includes("synthesis"));
  assert.equal(measured(g)[0].waitMs, null);
});

test("pause controls need both rendered sound and confirmation of the final reply", () => {
  const { analyzeCase } = require("./cases.cjs");
  for (const mutate of [
    (g) => {
      g.spans[1] = [];
    },
    (g) => {
      g.spans[1][0][1] -= 4800;
    },
    (g) => {
      g.signal = [];
    },
    (g) => {
      g.events = g.events.filter((e) => e.kind !== "audio.playback");
    },
    (g) => {
      g.events.find((e) => e.kind === "audio.playback").result = "unknown";
    },
  ]) {
    const g = pauseCase();
    mutate(g);
    assert.ok(analyzeCase(g, 1, 600).issues.length, String(mutate));
  }
});

test("audio cues stay inside calibration and follow the previous browser event, even on a failed turn", () => {
  for (const shift of [-60000, -1000, 60000]) {
    const g = fixture();
    g.turns[4].origin += shift;
    const turns = measured(g);
    assert.ok(turns[4].issues.includes("clock_window"));
    assert.deepEqual(
      turns.slice(0, 4).flatMap((t) => t.issues),
      [],
    );
  }
  const { analyzeCase } = require("./cases.cjs");
  const paused = pauseCase();
  paused.frame += 48000 * 60;
  assert.ok(analyzeCase(paused, 1, 600).issues.includes("clock_window"));
});

// Reuse the interruption and failed-reply pair from the checked-in sample.
// The pulse lasts 20 ms. For the quiet control, the held HTTP response only
// closes after observation ends, and the full 1600 ms of audio drains.
function pulseCase(name) {
  const g = fixture();
  const tone = name === "tone";
  g.name = name;
  g.turns = g.turns.slice(-2);
  const [first, second] = g.turns;
  g.events = g.events.slice(first.cursor);
  second.cursor -= first.cursor;
  first.cursor = 0;
  g.windowEnd = second.origin + g.frame / 48 + 10;
  first.requests[0].tailSilenceMs = 20;
  const signal = g.spans[0].slice(-2);
  signal[1][1] = second.startFrame + 20 * 48;
  g.signal = signal;
  g.spans = [signal.slice(0, tone ? 2 : 1), g.spans[1].slice(-1)];
  const evidence = g.evidence;
  evidence.answers = evidence.answers.slice(-2, tone ? undefined : -1);
  evidence.review.length = evidence.answers.length;
  evidence.scored.length = evidence.answers.length;
  evidence.questions[0].answers.length = evidence.answers.length;
  if (tone) {
    const endpoint = second.core.find((e) => e.kind === "endpoint");
    endpoint.through -= 15;
    evidence.answers[1].audio.end_sample -= 15 * 320;
  } else {
    const [sound] = g.spans[1];
    sound[1] = sound[0] + 1600 * 48;
    first.requests[0].cancelled = g.windowEnd + 1;
    g.events.length = second.cursor;
    for (const key of ["core", "chat", "asr", "requests"]) second[key] = [];
  }
  for (const row of g.turns)
    for (const e of [...row.core, ...row.chat, ...row.asr, ...row.requests])
      e.input -= 3;
  return g;
}

test("both pulse controls need real playback after the first packet and during the pulse", () => {
  const { analyzeCase } = require("./cases.cjs");
  for (const name of ["quiet", "tone"]) {
    const g = pulseCase(name);
    assert.deepEqual(analyzeCase(g, 1, 600).issues, []);
    const sound = g.spans[1][0];
    const shift = 200 * 48;
    sound[0] -= shift;
    if (name === "quiet") sound[1] -= shift;
    assert.ok(analyzeCase(g, 1, 600).issues.includes("render"));
  }
  const g = pulseCase("quiet");
  g.spans[1][0][1] = g.frame;
  assert.ok(analyzeCase(g, 1, 600).issues.includes("natural_end"));
});

test("the held reply is acknowledged as unknown only after the interruption notice", () => {
  const { analyzeCase } = require("./cases.cjs");
  const tooEarly = (g) => {
    const cursor = g.turns.at(-1).cursor;
    const ack = g.events[cursor + 1];
    assert.equal(ack.kind, "audio.playback");
    // Browser callbacks can share a rounded timestamp. Event order still matters.
    ack.at = g.events[cursor].at;
    [g.events[cursor], g.events[cursor + 1]] = [ack, g.events[cursor]];
  };
  const paired = fixture();
  tooEarly(paired);
  assert.ok(measured(paired)[3].issues.includes("interrupted_segment"));
  for (const mutate of [
    tooEarly,
    (g) => g.events.splice(g.turns[1].cursor + 1, 1),
    (g) => {
      g.events[g.turns[1].cursor + 1].result = "ready";
    },
  ]) {
    const tone = pulseCase("tone");
    mutate(tone);
    assert.ok(analyzeCase(tone, 1, 600).issues.includes("interrupted_segment"));
  }
  const quiet = pulseCase("quiet");
  quiet.events.push({
    ...quiet.events.at(-1),
    kind: "audio.playback",
    result: "unknown",
  });
  assert.ok(analyzeCase(quiet, 1, 600).issues.includes("interrupted_segment"));
});

test("the failed reply after a strong pulse needs one terminal failure after the TTS error", () => {
  const { analyzeCase } = require("./cases.cjs");
  for (const mutate of [
    (events) => events.pop(),
    (events) => {
      events.at(-1).result = "sent";
    },
    (events) => {
      events.push({ ...events.at(-1) });
    },
    (events) => {
      const end = events.pop();
      end.at = events.at(-1).at;
      events.splice(-1, 0, end);
    },
  ]) {
    const g = pulseCase("tone");
    mutate(g.events);
    assert.ok(analyzeCase(g, 1, 600).issues.includes("failure_control"));
    const paired = fixture();
    mutate(paired.events);
    assert.ok(measured(paired)[4].issues.includes("fallback"));
  }
});

test("late status of the previous reply may arrive between scheduling and the next cue", () => {
  const g = fixture();
  const row = g.turns[1];
  const status = g.events[--row.cursor];
  assert.equal(status.kind, "audio.reply.status");
  status.at = row.origin + row.startFrame / 48 - 25;
  assert.deepEqual(
    measured(g).flatMap((t) => t.issues),
    [],
  );
});

test("a tone cannot explain audio that stopped well before the interruption notice", () => {
  const { analyzeCase } = require("./cases.cjs");
  const g = pulseCase("tone");
  const { cursor } = g.turns[1];
  for (const event of g.events.slice(cursor, cursor + 2)) event.at += 200;
  assert.ok(analyzeCase(g, 1, 600).issues.includes("interruption"));
});
