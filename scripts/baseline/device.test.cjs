const assert = require("node:assert/strict");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const { template, review, ObservationError } = require("./device.cjs");

// Invented boundary indices for arithmetic tests only. Never use as evidence.
function fixture(runs = 1) {
  const data = template(runs);
  for (const [index, capture] of data.captures.entries()) {
    const split = capture.synthesis === "sentence";
    const env = capture.environment;
    for (const key of Object.keys(env)) env[key] = "fixture";
    env.recorderHz = 44100;
    capture.physicalDevice = capture.realProviders = true;
    for (const [n, group] of capture.groups.entries()) {
      group.inputSet = `set-${n}`;
      group.syncFrame = 2205;
      group.syncUs = 1800000000000000 + (index * runs + n) * 20000000;
      group.completed = group.reviewed = true;
      for (const [i, t] of group.turns.entries()) {
        const failure = t.sample === "failure";
        const start = group.syncFrame + 44100 * (2 * i + 1);
        const host = group.syncUs + (2 * i + 1) * 1000000;
        Object.assign(t, {
          speechEnd: start,
          endpointsUs: [host + 500000],
          generatedUs: host + (t.sample === "long" ? 900000 : 600000),
          firstPlay: failure ? null : start + (split ? 30870 : 44100),
          result: failure ? "tts" : "ok",
          requests: split && t.sample === "long" ? 4 : split && failure ? 2 : 1,
          falseInterrupt: 0,
          resumed: 0,
        });
        if (t.sample === "interrupt") {
          t.bargeStart = start + 66150;
          t.oldStop = t.bargeStart + 882;
          t.missed = 0;
        }
      }
    }
  }
  return data;
}

test("recompute both channels from a shared recording clock, excluding the failure only from latencies", () => {
  const data = fixture(2);
  const channels = review(data);
  assert.deepEqual(
    channels.map((s) => s.mode),
    ["opus", "pcm"],
  );
  for (const { whole, sentence, changes, issues } of channels) {
    assert.deepEqual(issues, []);
    assert.deepEqual(changes, [0, 0, 3, 0, 1, 0, 0, 3, 0, 1]);
    assert.equal(whole.requests, 10);
    assert.equal(sentence.requests, 18);
    assert.deepEqual(whole.wait, { n: 8, median: 1000, p95: 1000 });
    assert.deepEqual(sentence.wait, { n: 8, median: 700, p95: 700 });
    assert.deepEqual(sentence.endpoint, { n: 8, median: 500, p95: 500 });
    assert.deepEqual(sentence.interrupt, { n: 2, median: 20, p95: 20 });
    assert.equal(sentence.failed, 2);
    assert.equal(sentence.success, 8);
  }
});

test("do not mix loopback, unreviewed, incomplete, or mismatched captures", () => {
  assert.throws(
    () => review(require("../../docs/measurements/paired-playback.json")),
    ObservationError,
  );
  assert.throws(() => review(template(1)), ObservationError);
  for (const change of [
    (c) => Object.assign(c, { physicalDevice: false }),
    (c) => Object.assign(c, { realProviders: false }),
    (c) => Object.assign(c.groups[0], { reviewed: false }),
    (c) => Object.assign(c.environment, { tts: "other" }),
    (c) => Object.assign(c.environment, { recorderHz: 48000 }),
    (c) => Object.assign(c.environment, { vad: " " }),
    (c) => Object.assign(c.groups[0], { inputSet: "other" }),
    (c) => Object.assign(c.groups[0], { syncUs: null }),
    (c) => c.groups.pop(),
    (c) => Object.assign(c, { mode: "opus" }),
    (c) => c.groups[0].turns.reverse(),
    (c) => c.groups[0].turns.pop(),
  ]) {
    const data = fixture();
    change(data.captures.at(-1));
    assert.throws(() => review(data), ObservationError, String(change));
  }
});

test("missing or contradictory timing, counts and overlap never become fast samples", () => {
  const [pause, , , interruption, failure] =
    fixture().captures[0].groups[0].turns;
  for (const [index, fields] of [
    [0, { firstPlay: null }],
    [0, { firstPlay: pause.speechEnd + 1 }],
    [0, { endpointsUs: [] }],
    [0, { generatedUs: pause.endpointsUs[0] - 1 }],
    [0, { generatedUs: failure.generatedUs }],
    [0, { requests: 0 }],
    [0, { requests: 0.1 }],
    [1, { falseInterrupt: null }],
    [1, { resumed: -1 }],
    [3, { oldStop: interruption.bargeStart - 1 }],
    [3, { bargeStart: interruption.firstPlay }],
    [3, { bargeStart: failure.speechEnd + 1, oldStop: failure.speechEnd + 2 }],
    [4, { requests: null }],
    [4, { firstPlay: failure.speechEnd + 44100 }],
  ]) {
    const data = fixture();
    Object.assign(data.captures[0].groups[0].turns[index], fields);
    assert.throws(() => review(data), ObservationError, JSON.stringify(fields));
  }
});

test("reusing one session or interrupting unfinished generation cannot establish a playback comparison", () => {
  for (const index of [0, 3]) {
    const data = fixture(2);
    const duplicate = structuredClone(data.captures[0].groups[0]);
    duplicate.inputSet = "set-1";
    data.captures[index].groups[1] = duplicate;
    assert.throws(() => review(data), /重复/);
  }
  const data = fixture();
  const group = data.captures.at(-1).groups[0];
  const turn = group.turns[3];
  turn.generatedUs =
    group.syncUs + ((turn.bargeStart - group.syncFrame) * 1000000) / 44100 + 1;
  assert.throws(() => review(data), /打断.*全文/);
});

test("one channel can fail independently on each M2 condition", () => {
  const [pause, , long, interrupt] = fixture().captures.at(-1).groups[0].turns;
  for (const [pattern, index, fields] of [
    [/P95/, 0, { firstPlay: pause.firstPlay + 22050 }],
    [/全文/, 2, { firstPlay: long.speechEnd + 39690 }],
    [/打断等待/, 3, { oldStop: interrupt.oldStop + 1 }],
    [/误打断/, 1, { falseInterrupt: 1 }],
    [/漏打断/, 3, { missed: 1 }],
    [
      /提前截断/,
      0,
      { endpointsUs: [pause.endpointsUs[0] - 700000, ...pause.endpointsUs] },
    ],
    [/复播/, 3, { resumed: 1 }],
  ]) {
    const data = fixture();
    Object.assign(data.captures.at(-1).groups[0].turns[index], fields);
    const [opus, pcm] = review(data);
    assert.deepEqual(opus.issues, []);
    assert.match(pcm.issues.join(" "), pattern);
  }
  const data = fixture();
  const group = data.captures.at(-1).groups[0];
  group.completed = false;
  assert.match(review(data)[1].issues.join(" "), /完成/);
  group.completed = true;
  for (const row of group.turns.slice(0, 4))
    row.firstPlay = row.speechEnd + 44100;
  assert.match(review(data)[1].issues.join(" "), /中位数/);
});

test("ordinary failures are visible and cannot improve a result by dropping a slow turn", () => {
  const data = fixture();
  const c = data.captures.find(
    (c) => c.mode === "opus" && c.synthesis === "sentence",
  );
  Object.assign(c.groups[0].turns[0], {
    result: "tts",
    firstPlay: null,
    requests: 3,
  });
  const [{ sentence, issues, changes }] = review(data);
  assert.equal(sentence.failed, 2);
  assert.equal(sentence.wait.n, 3);
  assert.equal(sentence.requests, 11);
  assert.equal(changes[0], 2);
  assert.ok(issues.length > 0);
  assert.equal(review(data)[0].incomplete, true);
});

test("offline CLI protects files, separates pending from a failed comparison and never dumps input", (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "m2-test-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const file = path.join(dir, "study.json");
  const run = (...args) =>
    spawnSync(
      process.execPath,
      [require.resolve("../measure-device.cjs"), ...args],
      { env: {}, encoding: "utf8" },
    );
  assert.equal(run("--template", file, "--runs", "1").status, 0);
  assert.equal(fs.statSync(file).mode & 0o077, 0);
  const original = fs.readFileSync(file, "utf8");
  assert.deepEqual(JSON.parse(original), template(1));
  assert.notEqual(run("--template", file).status, 0);
  assert.equal(fs.readFileSync(file, "utf8"), original);
  assert.equal(run("--report", file).status, 2);
  assert.equal(run("--report", file, "--runs", "2").status, 2);
  assert.equal(run("--template", `${file}x`, "--runs", "0").status, 2);
  const data = fixture();
  fs.writeFileSync(file, JSON.stringify(data));
  const result = run("--report", file);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /人工复核/);
  assert.match(result.stdout, /0 0 3 0 1/);
  data.captures[0].groups[0].turns[0].resumed++;
  fs.writeFileSync(file, JSON.stringify(data));
  assert.equal(run("--report", file).status, 1);
  data.captures[0].groups[0].turns[3].missed = 1;
  fs.writeFileSync(file, JSON.stringify(data));
  assert.equal(run("--report", file).status, 2);
  fs.writeFileSync(file, '{"broken":"private-diagnostic",}');
  const invalid = run("--report", file);
  assert.equal(invalid.status, 2);
  assert.doesNotMatch(invalid.stdout + invalid.stderr, /private-diagnostic/);
});

test("marker import accepts only one ordered Core stream per group and leaves acoustic evidence blank", (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "m2-markers-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const file = path.join(dir, "study.json");
  const run = () =>
    spawnSync(
      process.execPath,
      [
        require.resolve("../measure-device.cjs"),
        "--template",
        file,
        "--runs",
        "1",
        "--markers",
        dir,
      ],
      { env: {}, encoding: "utf8" },
    );
  const source = fixture();
  let last;
  for (const { mode, synthesis, groups } of source.captures) {
    const stream = groups[0].turns
      .map(
        (t) =>
          `baseline endpoint ${t.endpointsUs[0]}\nbaseline generated ${t.generatedUs}\n`,
      )
      .join("");
    const name = path.join(dir, `${mode}-${synthesis}-1.log`);
    fs.writeFileSync(name, stream);
    last = { name, stream };
  }
  for (const bad of [
    "",
    last.stream.slice(last.stream.indexOf("\n") + 1),
    last.stream.replace("endpoint", "generated"),
    `${last.stream}private-diagnostic\n`,
  ]) {
    fs.writeFileSync(last.name, bad);
    const failure = run();
    assert.equal(failure.status, 2);
    assert.doesNotMatch(failure.stderr, /private-diagnostic/);
    assert.equal(fs.existsSync(file), false);
  }
  fs.writeFileSync(last.name, last.stream);
  const result = run();
  assert.equal(result.status, 0, result.stderr);
  const loaded = JSON.parse(fs.readFileSync(file, "utf8"));
  const expected = template(1);
  for (const [i, c] of expected.captures.entries()) {
    for (const [j, row] of c.groups[0].turns.entries()) {
      const { endpointsUs, generatedUs } =
        source.captures[i].groups[0].turns[j];
      Object.assign(row, { endpointsUs, generatedUs });
    }
  }
  assert.deepEqual(loaded, expected);
  assert.throws(() => review(loaded));
});
