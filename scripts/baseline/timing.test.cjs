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
