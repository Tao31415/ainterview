const assert = require("node:assert/strict");
const test = require("node:test");
const { longReply, protection, checkSchedule } = require("./duplex.cjs");

function fixture(enabled = true) {
  const sizes = enabled ? [1, 4, 4, 4, 4, 4, 4, 4, 1] : Array(30).fill(1);
  const g = {
    flow: { wire: [], scheduled: [], negotiated: enabled, reduced: [] },
    events: [],
    spans: [[], []],
    sync: [0, 20000].map((t) => ({ browser: [t, t, t], core: [t, t, t] })),
    turns: [{}, {}, { startFrame: 0, requests: [] }, { startFrame: 700000 }],
  };
  let sample = 4800;
  let played = 0;
  let at = 0;
  for (let i = 0; i < 30; i++) {
    const a = sample + i * 21120;
    g.spans[1].push([a + 5760, a + 21120]);
  }
  for (const [i, size] of sizes.entries()) {
    g.turns[2].requests.push({ at: at + 1, reply: 1 });
    for (let j = 0; j < size * 22; j++) {
      at += 20;
      g.flow.wire.push({
        kind: "packet",
        at,
        reply: 1,
        index: i + 1,
        samples: 960,
      });
      g.flow.scheduled.push([sample - 4800, sample, 960]);
      sample += 960;
      played += 960;
      if (enabled && played % 4800 === 0)
        g.flow.wire.push({
          kind: "audio.progress",
          at,
          reply: 1,
          samples: played,
          attempt: 1,
        });
    }
    const ack = { kind: "audio.playback", at, reply: 1, index: i + 1 };
    g.flow.wire.push(ack);
    g.events.push({ ...ack });
  }
  return g;
}

test("long reply retains every pause and frame in both arms", () => {
  for (const enabled of [false, true]) {
    const report = longReply(fixture(enabled), enabled);
    assert.equal(report.underruns, 0);
    assert.equal(report.peakMs, 120);
  }
  const g = fixture();
  g.spans[1].at(-1)[0] += 960;
  assert.equal(longReply(g, true).underruns, 1);
});

test("duration, ordering, two-segment limit and consumed credit are independently verified", () => {
  for (const mutate of [
    (g) => g.flow.scheduled.pop(),
    (g) => {
      g.flow.scheduled[1][0] = -1;
    },
    (g) => {
      g.flow.wire[0].index = 2;
    },
    (g) => {
      g.flow.wire[0].samples = 961;
    },
    (g) => {
      g.flow.wire.find((e) => e.kind === "audio.progress").attempt = 2;
    },
    (g) => {
      g.flow.wire.find((e) => e.kind === "audio.progress").samples = 48000;
    },
    (g) => {
      g.flow.wire = g.flow.wire.filter((e) => e.kind !== "audio.progress");
    },
    (g) => {
      g.turns[2].requests[2].at = 0;
    },
    (g) => g.events.shift(),
    (g) => g.spans[1].pop(),
  ]) {
    const g = fixture();
    mutate(g);
    assert.throws(() => longReply(g, true), String(mutate));
  }
});

function pulse() {
  return {
    flow: {
      negotiated: true,
      reduced: [[5280, 9120]],
      wire: [{ kind: "audio.duck", at: 109, reply: 4, attempt: 1 }],
    },
    turns: [{ requests: [{ reply: 4 }] }, { origin: 0, startFrame: 4800 }],
    spans: [[], [[0, 80000]]],
  };
}
test("one isolated tone lowers the old audio then restores it", () => {
  assert.equal(protection(pulse(), true, "tone"), 80);
  for (const mutate of [
    (g) => {
      g.flow.negotiated = false;
    },
    (g) => g.flow.wire.pop(),
    (g) => {
      g.flow.wire[0].reply = 5;
    },
    (g) => {
      g.flow.reduced[0][1] = 80000;
    },
    (g) => g.flow.reduced.pop(),
    (g) => {
      g.flow.reduced[0][0] = 4200;
    },
  ]) {
    const g = pulse();
    mutate(g);
    assert.throws(() => protection(g, true, "tone"), String(mutate));
  }
  assert.throws(() => protection(pulse(), true, "quiet"));
});

test("a confirmed interruption preserves the first voiced frame and never resumes", () => {
  const g = pulse();
  g.spans[1][0][1] = 7200;
  g.flow.reduced[0][1] = 7200;
  g.events = [{ kind: "barge-in", at: 150 }];
  g.turns[1].cursor = 0;
  g.turns[1].asr = [{ samples: 5120 }];
  g.evidence = {
    answers: [{ audio: { start_sample: 320, end_sample: 5440 } }],
  };
  assert.equal(protection(g, true), 40);
  g.turns[1].asr[0].samples -= 320;
  assert.throws(() => protection(g, true));
  g.turns[1].asr[0].samples = 5120;
  g.spans[1][0][1] += 2400;
  assert.throws(() => protection(g, true));
});

test("a missing schedule after the long reply is still rejected", () => {
  const g = fixture();
  g.frame = 800000;
  g.turns[0].requests = [];
  g.turns[1].requests = [];
  g.turns[2].requests[0].status = 200;
  g.turns[3].requests = [{ status: 200, reply: 2 }];
  g.flow.wire.push({
    kind: "packet",
    reply: 2,
    index: 1,
    at: 14500,
    samples: 960,
  });
  g.flow.scheduled.push([700000, 700000, 960]);
  checkSchedule(g);
  g.flow.scheduled.pop();
  assert.throws(() => checkSchedule(g));
});
