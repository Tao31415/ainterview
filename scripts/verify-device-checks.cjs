// #53: no configured providers, no physical devices. Use Chromium's own
// MediaStreamTracks, AudioWorklet and Web Audio clock for both wire formats.
const assert = require("node:assert/strict");
const http = require("node:http");
const {
  runBrowser,
  button,
  click,
  visible,
  wait,
} = require("./browser-fixture.cjs");

function devices() {
  if (location.protocol !== "http:") return;
  window.tracks = [];
  window.captures = [];
  window.playbacks = [];
  window.requests = 0;
  window.blockPlayback = true;
  window.permission = "deny";
  window.held = {};
  window.hold = {};
  const pause = async (step) => {
    if (!window.hold[step]) return;
    delete window.hold[step];
    await new Promise((resolve) => {
      window.held[step] = resolve;
    });
  };

  let input;
  navigator.mediaDevices.getUserMedia = async ({ audio }) => {
    window.requests++;
    if (!audio || window.permission === "deny")
      throw new DOMException("denied", "NotAllowedError");
    await pause("grant");
    input ??= new AudioContext({ sampleRate: 48000 });
    const { stream } = input.createMediaStreamDestination();
    window.tracks.push(...stream.getTracks());
    return stream;
  };

  const capture = AudioContext.prototype.createMediaStreamSource;
  AudioContext.prototype.createMediaStreamSource = function (stream) {
    const source = capture.call(this, stream);
    window.captures.push(this);
    return source;
  };
  const resume = AudioContext.prototype.resume;
  AudioContext.prototype.resume = async function () {
    if (window.captures.includes(this)) {
      await pause("capture");
    } else {
      window.playbacks.push(this);
      if (window.blockPlayback)
        throw new DOMException("blocked", "NotAllowedError");
      await pause("playback");
    }
    return resume.call(this);
  };

  window.sounds = [];
  for (const node of [OscillatorNode, AudioBufferSourceNode]) {
    const start = node.prototype.start;
    node.prototype.start = function (...args) {
      const event = { start: this.context.currentTime };
      this.addEventListener("ended", () => {
        event.duration = this.context.currentTime - event.start;
      });
      start.apply(this, args);
      window.sounds.push(event);
    };
  }
}

function observe(p, state) {
  state.sent = [];
  state.received = [];
  p.on("request", (request) => {
    if (request.method() !== "GET") state.sent.push(request.method());
  });
  p.on("websocket", (socket) => {
    if (new URL(socket.url()).pathname !== "/ws") return;
    socket.on("framesent", () => state.sent.push("duplex"));
    socket.on("framereceived", ({ payload }) => {
      state.received.push(
        typeof payload === "string" ? JSON.parse(payload) : { type: "binary" },
      );
    });
  });
}

async function hold(p, step, action) {
  await p.evaluate((key) => {
    window.hold[key] = true;
  }, step);
  await click(p, action);
  await p.waitForFunction((key) => Boolean(window.held[key]), step);
}

async function release(p, step) {
  await p.evaluate((key) => {
    window.held[key]();
    delete window.held[key];
  }, step);
}

async function released(p) {
  await p.waitForFunction(
    () =>
      window.tracks.every((track) => track.readyState === "ended") &&
      [...window.captures, ...window.playbacks].every(
        (ctx) => ctx.state === "closed",
      ),
  );
}

async function verifyRecovery(p, mode) {
  const mic = p.getByTestId("check-mic");
  const playback = p.getByTestId("check-playback");
  for (const kind of ["mic", "playback", "asr", "tts", "llm"])
    await visible(p.getByTestId(`check-${kind}`), "待检查");
  assert.deepEqual(
    await p.evaluate(() => [
      window.requests,
      window.playbacks.length,
      window.sounds.length,
    ]),
    [0, 0, 0],
  );
  await click(p, "检查麦克风");
  await visible(mic, "麦克风权限被拒绝");
  await visible(mic, "网站设置中允许访问");
  await visible(mic, "先用文字练习");
  const denied = await mic.innerText();
  await visible(playback, "待检查");
  await click(p, "检查播放");
  await visible(playback, "请允许网站播放声音");
  const blocked = await playback.innerText();
  assert.equal(await mic.innerText(), denied);
  await released(p);
  await p.evaluate(() => {
    window.permission = "allow";
  });
  await click(p, "重试麦克风");
  await visible(mic, "可用");
  await released(p);
  assert.deepEqual(
    await p.evaluate(() => [
      window.requests,
      window.tracks.length,
      window.captures.length,
      window.sounds.length,
    ]),
    [2, 1, 1, 0],
  );
  assert.equal(await playback.innerText(), blocked);
  await p.evaluate(() => {
    window.blockPlayback = false;
  });
  await click(p, "重试播放");
  await visible(playback, "可用");
  await visible(mic, "可用");
  await released(p);
  const sounds = await p.evaluate(() => window.sounds);
  assert.equal(sounds.length, 1);
  assert.ok(sounds[0].duration > 0 && sounds[0].duration < 1);
  assert.equal(await p.evaluate(() => window.requests), 2);
  console.log(
    "PASS",
    mode,
    "quiet first load, independent denials, capture and short tone retries",
  );
}

async function verifyCancellation(p, mode) {
  const mic = p.getByTestId("check-mic");
  const playback = p.getByTestId("check-playback");
  await hold(p, "grant", "复查麦克风");
  await visible(mic, "检查中");
  await click(p, "取消麦克风检查");
  await visible(mic, "待检查");
  // Deliver the old grant while a new attempt already owns a live track.
  await hold(p, "capture", "检查麦克风");
  await release(p, "grant");
  await p.waitForFunction(() => window.tracks[2]?.readyState === "ended");
  assert.equal(await p.evaluate(() => window.tracks[1].readyState), "live");
  await visible(mic, "检查中");
  await hold(p, "playback", "复查播放");
  await click(p, "取消麦克风检查");
  await visible(mic, "待检查");
  assert.equal(await p.evaluate(() => window.tracks[1].readyState), "ended");
  await visible(playback, "检查中");
  await click(p, "取消播放检查");
  await visible(playback, "待检查");
  await released(p);
  await release(p, "capture");
  await release(p, "playback");
  await visible(mic, "待检查");
  await visible(playback, "待检查");
  assert.equal(await p.evaluate(() => window.captures.length), 2);
  console.log(
    "PASS",
    mode,
    "late grant during retry, cancel live capture and playback independently",
  );
}

async function verifyLostInput(p, mode) {
  const mic = p.getByTestId("check-mic");
  await hold(p, "capture", "检查麦克风");
  // The device can go away while Web Audio is starting.
  await p.evaluate(() => {
    window.tracks.at(-1).stop();
  });
  await release(p, "capture");
  await mic.getByText("检查中…").waitFor({ state: "hidden" });
  assert.match(await mic.innerText(), /找不到麦克风/);
  await released(p);
  console.log("PASS", mode, "lost input during initialization");
}

async function verifyTimeouts(p, mode) {
  const mic = p.getByTestId("check-mic");
  const playback = p.getByTestId("check-playback");
  const micTimeout = () =>
    mic
      .getByRole("alert")
      .filter({ hasText: "检查超时" })
      .waitFor({ timeout: 25000 });
  const [tracks, captures, sounds] = await p.evaluate(() => [
    window.tracks.length,
    window.captures.length,
    window.sounds.length,
  ]);
  await hold(p, "capture", "重试麦克风");
  assert.equal(await p.evaluate(() => window.tracks.at(-1).readyState), "live");
  await hold(p, "playback", "检查播放");
  await visible(playback, "播放超时");
  await visible(mic, "检查中");
  await release(p, "playback");
  await micTimeout();
  await released(p);
  await release(p, "capture");
  await hold(p, "grant", "重试麦克风");
  await micTimeout();
  await click(p, "重试麦克风");
  await visible(mic, "可用");
  await release(p, "grant");
  await p.waitForFunction(
    (count) => window.tracks.length === count,
    tracks + 3,
  );
  await released(p);
  await visible(mic, "可用");
  await visible(playback, "播放超时");
  assert.equal(await p.evaluate(() => window.sounds.length), sounds);
  await click(p, "重试播放");
  await visible(playback, "可用");
  await released(p);
  assert.deepEqual(
    await p.evaluate(() => [window.captures.length, window.sounds.length]),
    [captures + 2, sounds + 1],
  );
  console.log(
    "PASS",
    mode,
    "real capture, permission and playback timeouts, late grant after retry",
  );
}

async function verify({ p, mode, state, history }) {
  async function idle() {
    assert.deepEqual(await history(), []);
    const score = await p.request.get(new URL("/score", p.url()).href);
    assert.equal(score.status(), 404);
    assert.equal(await p.getByTestId("transcript").innerText(), "（暂无对话）");
    assert.equal(state.calls, 0);
    assert.deepEqual(state.sent, []);
    assert.ok(await button(p, "开始会话").isDisabled());
  }
  await wait(() => state.received.length >= 2, "first snapshot");
  const first = state.received[1].data;
  assert.equal(first.status, "idle");
  assert.equal(first.session_id, "");
  assert.deepEqual(first.messages, []);
  await idle();
  await verifyRecovery(p, mode);
  await verifyCancellation(p, mode);
  await verifyLostInput(p, mode);
  await verifyTimeouts(p, mode);
  await idle();
  await p.reload();
  await visible(p, "双工通道已连接");
  await wait(() => state.received.length >= 4, "fresh snapshot");
  assert.deepEqual(
    state.received.map((e) => e.type),
    ["hello", "session.snapshot", "hello", "session.snapshot"],
  );
  assert.deepEqual(state.received[3].data, first);
  await idle();
  console.log(
    "PASS",
    mode,
    "no uploads, model calls, transcripts, history or scores, identical idle snapshots",
  );
}

runBrowser({
  provider() {
    const state = { calls: 0 };
    const server = http.createServer((_req, res) => {
      state.calls++;
      res.writeHead(500).end();
    });
    server.on("connect", (_req, socket) => {
      state.calls++;
      socket.destroy();
    });
    return { server, state };
  },
  devices,
  observe,
  prepare: (p) => visible(p, "双工通道已连接"),
  run: verify,
}).catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
