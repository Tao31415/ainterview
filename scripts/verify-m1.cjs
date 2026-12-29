// Run from the repository root. Use a separate temporary Core and loopback
// provider for each audio format. No model credentials or device input needed.
const assert = require("node:assert/strict");
const { spawn, execFileSync } = require("node:child_process");
const { once } = require("node:events");
const fs = require("node:fs");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const { chromium } = require("playwright");

const project = path.resolve(__dirname, "..");
const scratch = fs.mkdtempSync(path.join(os.tmpdir(), "ainterview-m1-"));
const host = "127.0.0.1";
async function port() {
  const temp = http.createServer().listen(0, host);
  await once(temp, "listening");
  const value = temp.address().port;
  await new Promise((resolve) => temp.close(resolve));
  return value;
}
async function wait(test, what) {
  const until = Date.now() + 12000;
  while (!(await test())) {
    if (Date.now() > until) throw Error(`Timed out waiting for ${what}`);
    await new Promise((r) => setTimeout(r, 30));
  }
}
function gate() {
  let release;
  const promise = new Promise((resolve) => {
    release = resolve;
  });
  return { promise, release };
}

function provider() {
  const state = { asr: [], scores: [], replies: [], prompts: [] };
  const server = http.createServer(async (req, res) => {
    const buffers = [];
    for await (const chunk of req) buffers.push(chunk);
    const body = Buffer.concat(buffers);
    if (req.url === "/v1/audio/transcriptions") {
      // Distinguish the preflight's silent WAV from an utterance.
      const offset = body.indexOf("data", body.indexOf("RIFF")) + 8;
      const bytes = body.readUInt32LE(offset - 4);
      let text = "";
      if (body.subarray(offset, offset + bytes).some((x) => x !== 0)) {
        const pending = state.recognition;
        if (!pending) {
          res.writeHead(400).end();
          return;
        }
        state.asr.push(pending);
        text = await pending.promise;
      }
      res
        .writeHead(200, { "Content-Type": "application/json" })
        .end(JSON.stringify({ text }));
      return;
    }
    if (req.url === "/v1/audio/speech") {
      const audio = Buffer.alloc(24000 * 2 * 3);
      for (let i = 0; i < audio.length / 2; i++)
        audio.writeInt16LE(Math.round(1400 * Math.sin(i * 0.13)), i * 2);
      res.writeHead(200, { "Content-Type": "audio/pcm" }).end(audio);
      return;
    }
    if (req.url !== "/v1/chat/completions") return res.writeHead(404).end();
    const { messages, model } = JSON.parse(body);
    const system = messages[0].content;
    const turns = messages.slice(1).map((m) => m.content);
    let content = "OK";
    if (system.includes("evaluator")) {
      const result = gate();
      state.scores.push({ model, turns, system, ...result });
      content = JSON.stringify(await result.promise);
    } else if (!system.includes("Reply with OK")) {
      state.replies.push(turns);
      state.prompts.push(system);
      content = `追问 ${turns.at(-1)}`;
    }
    res.writeHead(200, { "Content-Type": "text/event-stream" });
    res.end(
      `data: ${JSON.stringify({ choices: [{ delta: { content } }] })}\n\ndata: [DONE]\n\n`,
    );
  });
  return { state, server };
}

function simulatedDevices() {
  if (location.protocol !== "http:") return;
  window.allowed = false;
  window.tracks = [];
  window.liveSources = new Set();
  window.stops = 0;
  const start = AudioBufferSourceNode.prototype.start;
  const stop = AudioBufferSourceNode.prototype.stop;
  AudioBufferSourceNode.prototype.start = function (...args) {
    window.liveSources.add(this);
    this.addEventListener("ended", () => window.liveSources.delete(this));
    return start.apply(this, args);
  };
  AudioBufferSourceNode.prototype.stop = function (...args) {
    window.stops++;
    window.liveSources.delete(this);
    return stop.apply(this, args);
  };
  navigator.mediaDevices.getUserMedia = async () => {
    if (!window.allowed) throw new DOMException("denied", "NotAllowedError");
    const audio = new AudioContext({ sampleRate: 48000 });
    const dest = audio.createMediaStreamDestination();
    const osc = audio.createOscillator();
    const gain = audio.createGain();
    window.speak = () => {
      gain.gain.value = 0.3;
    };
    window.quiet = () => {
      gain.gain.value = 0;
    };
    gain.gain.value = 0;
    osc.connect(gain).connect(dest);
    osc.start();
    await audio.resume();
    window.tracks.push(...dest.stream.getTracks());
    return dest.stream;
  };
}

const button = (p, name) => p.getByRole("button", { name, exact: true });
const click = (p, name) => button(p, name).click();
const visible = (p, text) =>
  p.getByText(text, { exact: false }).first().waitFor({ state: "visible" });
async function check(p, kind) {
  const row = p.getByTestId(`check-${kind}`);
  if (!(await row.innerText()).includes("可用"))
    await row.getByRole("button").click();
  await visible(row, "可用");
}
async function savePractice(p, method, status = method === "PUT" ? 200 : 201) {
  const [response] = await Promise.all([
    p.waitForResponse(
      (r) =>
        r.request().method() === method &&
        r.url().includes("/practice-configs"),
    ),
    click(p, "保存练习配置"),
  ]);
  assert.equal(response.status(), status);
  await button(p, "保存练习配置").waitFor();
  if (response.ok()) return response.json();
}

async function prepare(p, url) {
  await p.getByTestId("config").waitFor();
  for (const key of ["llm", "asr", "tts"]) {
    const block = p.getByTestId(`config-${key}`);
    if (key !== "llm") await block.locator("summary").click();
    const address = block.getByLabel("Base URL");
    assert.equal(await address.inputValue(), "");
    await address.fill(url);
    await block.getByLabel("Model", { exact: true }).fill("original");
    if (key === "tts") await block.getByLabel("Voice").fill("local");
  }
  const panel = p.getByTestId("practice-config");
  await panel.getByLabel("当前练习配置").waitFor();
  await panel.getByLabel("配置名称").fill("甲");
  await panel.getByLabel("面试官角色").fill("original interviewer");
  await click(panel, "添加练习评分维度");
  await panel.getByPlaceholder("维度名").fill("depth");
  await panel.getByPlaceholder("评分标准").fill("original criteria");
  await panel.getByLabel("题目库").fill("original question");
  await savePractice(p, "PUT");
  await Promise.all([p.waitForEvent("load"), click(p, "保存配置")]);
  await visible(p, "双工通道已连接");
  await check(p, "llm");
  await click(p, "检查麦克风");
  await visible(p, "麦克风权限被拒绝");
}
async function answer(p, value) {
  await p.getByPlaceholder("输入消息…").fill(value);
  await click(p, "发送");
  await visible(p.getByTestId("transcript"), `追问 ${value}`);
}
async function microphone(p) {
  await click(p, "开启麦克风");
  await p.waitForFunction(() =>
    window.tracks.some((t) => t.readyState === "live"),
  );
}
async function voice(p, state, value) {
  const start = state.asr.length;
  state.recognition = gate();
  state.recognition.release(value);
  await p.evaluate(() => window.speak());
  await visible(p.getByTestId("barge-in"), "已触发 1 次");
  await p.evaluate(() => window.quiet());
  await wait(() => state.asr.length === start + 1, "voice recognition");
  await visible(p.getByTestId("transcript"), `追问 ${value}`);
  await p.waitForFunction(() => window.liveSources.size > 0);
}
async function stop(child) {
  if (child?.exitCode === null && !child.signalCode) {
    child.kill("SIGTERM");
    await once(child, "exit");
  }
}

async function verifyPractice(p, state, history, detail, row, restart) {
  const panel = p.getByTestId("practice-config");
  const selection = panel.getByLabel("当前练习配置");
  const name = panel.getByLabel("配置名称");
  const persona = panel.getByLabel("面试官角色");
  const bank = panel.getByLabel("题目库");
  const original = await selection.inputValue();
  assert.equal(original, "default");
  assert.equal(await persona.inputValue(), "original interviewer");
  await click(p, "开始会话");
  await visible(p, "进行中 · 控制页");
  assert.equal(
    await p.getByTestId("active-practice").innerText(),
    "本场配置 · 甲",
  );
  await answer(p, "A1");
  await name.fill("");
  await savePractice(p, "PUT", 400);
  await visible(panel, "名称不能为空");
  await p.reload();
  await visible(p, "进行中 · 控制页");
  assert.equal(await name.inputValue(), "甲");
  await name.fill("甲改后");
  await persona.fill("edited interviewer");
  await bank.fill("edited question");
  await panel.getByPlaceholder("评分标准").fill("edited criteria");
  await savePractice(p, "PUT");
  await click(panel, "新建配置");
  assert.equal(await name.inputValue(), "");
  await name.fill("乙");
  await persona.fill("second interviewer");
  await bank.fill("second question");
  await click(panel, "添加练习评分维度");
  await panel.getByPlaceholder("维度名").fill("clarity");
  await panel.getByPlaceholder("评分标准").fill("second criteria");
  const second = await savePractice(p, "POST");
  assert.notEqual(second.id, original);
  await restart();
  await p.reload();
  await visible(p, "进行中 · 控制页");
  assert.equal(await selection.inputValue(), second.id);
  assert.equal(await selection.locator("option").count(), 2);
  assert.equal(
    await p.getByTestId("active-practice").innerText(),
    "本场配置 · 甲",
  );
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["llm", "mic", "playback", "asr", "tts"])
    await check(p, kind);
  await click(p, "开始会话");
  await microphone(p);
  await voice(p, state, "A2");
  await click(p, "结束会话");
  await wait(() => state.scores.length === 1, "A evaluation");
  const first = state.scores[0];
  assert.deepEqual(first.turns, ["A1", "追问 A1", "A2", "追问 A2"]);
  assert.equal(state.prompts[0], state.prompts[1]);
  assert.match(state.prompts[1], /original interviewer/);
  assert.match(state.prompts[1], /original question/);
  assert.match(first.system, /original criteria/);
  assert.doesNotMatch(first.system, /edited|second/);
  first.release({ overall: 81, dimensions: [{ name: "depth", score: 81 }] });
  await visible(p.getByTestId("current-score"), "总分：81.0");
  await click(p, "开始会话");
  await visible(p, "进行中 · 控制页");
  assert.equal(
    await p.getByTestId("active-practice").innerText(),
    "本场配置 · 乙",
  );
  await answer(p, "B1");
  await click(p, "结束会话");
  await wait(() => state.scores.length === 2, "B evaluation");
  const last = state.scores[1];
  assert.match(state.prompts[2], /second interviewer/);
  assert.match(state.prompts[2], /second question/);
  assert.match(last.system, /second criteria/);
  assert.doesNotMatch(last.system, /edited|original/);
  assert.deepEqual(last.turns, ["B1", "追问 B1"]);
  last.release({ overall: 92, dimensions: [{ name: "clarity", score: 92 }] });
  await visible(p.getByTestId("current-score"), "总分：92.0");
  await selection.selectOption(original);
  await click(p, "重新评分");
  await wait(() => state.scores.length === 3, "latest evaluation");
  const rerun = state.scores[2];
  assert.deepEqual(rerun.turns, last.turns);
  assert.equal(
    rerun.system,
    last.system,
    "latest evaluation lost its opening criteria",
  );
  rerun.release({ overall: 93, dimensions: [{ name: "clarity", score: 93 }] });
  await visible(p.getByTestId("current-score"), "总分：93.0");
  const sessions = await history();
  assert.deepEqual(
    sessions.map((s) => s.practice_config.name),
    ["乙", "甲"],
  );
  for (const [session, label, prefix] of [
    [sessions[1], "甲", "original"],
    [sessions[0], "乙", "second"],
  ]) {
    const id = session.session_id;
    const { practice_config: saved } = await detail(id);
    assert.equal(saved.name, label);
    assert.equal(saved.persona, `${prefix} interviewer`);
    assert.deepEqual(saved.question_bank, [`${prefix} question`]);
    assert.equal(saved.rubric[0].criteria, `${prefix} criteria`);
    await row(id).click();
    const snapshot = p
      .getByTestId("history-detail")
      .getByTestId("session-practice-config");
    await visible(snapshot, label);
    await snapshot.locator("summary").click();
    for (const value of [
      saved.persona,
      saved.rubric[0].criteria,
      saved.question_bank[0],
    ])
      await visible(snapshot, value);
  }
  await selection.selectOption(original);
  assert.equal(await name.inputValue(), "甲改后");
  assert.equal(await bank.inputValue(), "edited question");
  await selection.selectOption(second.id);
  assert.equal(await name.inputValue(), "乙");
  await p.setViewportSize({ width: 375, height: 812 });
  assert.ok(
    await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
  );
}

async function verify(browser, mode) {
  const { server, state } = provider();
  server.listen(0, host);
  await once(server, "listening");
  const addr = `${host}:${await port()}`;
  const backend = `http://${addr}`;
  let uiPort = await port();
  while (addr === `${host}:${uiPort}`) uiPort = await port();
  const url = `http://${host}:${uiPort}/?audio=${mode}`;
  const dir = path.join(scratch, mode);
  fs.mkdirSync(dir);
  const env = {
    HOME: process.env.HOME,
    PATH: process.env.PATH,
    TMPDIR: os.tmpdir(),
    CORE_ADDR: addr,
    CORE_TARGET: backend,
    CORE_CONFIG: `${dir}/config.yaml`,
    CORE_DATA_DIR: dir,
  };
  const ctx = await browser.newContext({
    viewport: { width: 1200, height: 900 },
  });
  const errors = [];
  ctx.on("page", (page) => page.on("pageerror", (e) => errors.push(e.message)));
  ctx.setDefaultTimeout(9000);
  await ctx.addInitScript(simulatedDevices);
  const p = await ctx.newPage();
  const other = await ctx.newPage();
  const history = () => fetch(`${backend}/sessions`).then((r) => r.json());
  const detail = (id) =>
    fetch(`${backend}/sessions/${id}`).then((r) => r.json());
  const row = (id) => p.locator(`button.history-item[title="会话 ${id}"]`);
  const selected = p.getByTestId("history-detail");
  const expectSelection = async (id, text) => {
    await visible(selected, `历史会话 ${id}`);
    await visible(selected, text);
    assert.equal(await row(id).getAttribute("aria-pressed"), "true");
  };
  const result = (n) => ({
    overall: n,
    dimensions: [{ name: "depth", score: n }],
  });
  let core;
  let vite;
  try {
    core = spawn(`${scratch}/core`, [], { env, stdio: "ignore" });
    await wait(
      () =>
        fetch(`${backend}/healthz`)
          .then((x) => x.ok)
          .catch(() => false),
      "Core",
    );
    vite = spawn(
      `${project}/ui/node_modules/.bin/vite`,
      ["--host", host, "--port", String(uiPort), "--strictPort"],
      { cwd: `${project}/ui`, env, stdio: "ignore" },
    );
    await wait(
      () =>
        fetch(url)
          .then((x) => x.ok)
          .catch(() => false),
      "Vite",
    );
    await p.goto(url);
    await visible(
      p.getByTestId("audio-format"),
      mode === "pcm" ? "PCM" : "Opus",
    );
    await prepare(p, `http://${host}:${server.address().port}/v1`);
    if (process.argv.includes("--practice")) {
      await verifyPractice(p, state, history, detail, row, async () => {
        await stop(core);
        await visible(p, "重连中");
        core = spawn(`${scratch}/core`, [], { env, stdio: "ignore" });
        await visible(p, "双工通道已连接");
      });
      assert.deepEqual(errors, []);
      console.log(
        "PASS",
        mode,
        "practice snapshots, failed save, edit, switch, restart, voice, prompt, score, rerun, history, 375px",
      );
      return;
    }
    await other.goto(url);
    await check(other, "llm");
    assert.deepEqual(await history(), []);
    assert.equal(state.scores.length, 0);
    console.log(
      "PASS",
      mode,
      "empty config, denied mic, checks create no session",
    );

    for (const timing of ["flush", "pending", "timeout"]) {
      // Hold A's score across the entire next session. A second speech
      // onset interrupts real scheduled playback before we end the session.
      const a = `A-${timing}`;
      const b = `B-${timing}`;
      const before = state.scores.length;
      const count = (await history()).length;
      await check(p, "llm");
      await click(p, "开始会话");
      await visible(p, "进行中 · 控制页");
      await click(other, "开始会话");
      await visible(other, "进行中 · 只读");
      assert.ok(await button(other, "结束会话").isDisabled());
      assert.ok(await button(other, "发送").isDisabled());
      await click(p, "开始会话");
      await answer(p, a);
      await p.evaluate(() => {
        window.allowed = true;
      });
      for (const kind of ["mic", "playback", "asr", "tts"])
        await check(p, kind);
      await microphone(p);
      const spoken = `${a}语音`;
      await voice(p, state, spoken);
      const stops = await p.evaluate(() => window.stops);
      const n = state.asr.length;
      const last = gate();
      state.recognition = last;
      await p.evaluate(() => window.speak());
      await visible(p.getByTestId("barge-in"), "已触发 2 次");
      await p.waitForFunction((n) => window.stops > n, stops);
      if (timing !== "flush") {
        await p.evaluate(() => window.quiet());
        await wait(() => state.asr.length === n + 1, "ASR in progress");
      } else assert.equal(state.asr.length, n);
      await click(p, "结束会话");
      await visible(p, "收尾中");
      assert.ok(
        await p.evaluate(
          () =>
            window.tracks.every((t) => t.readyState === "ended") &&
            !window.liveSources.size,
        ),
      );
      await wait(() => state.asr.length === n + 1, "end flush");
      assert.ok(await button(p, "开始会话").isDisabled());
      assert.equal(state.scores.length, before);
      assert.equal((await history()).length, count);
      if (timing === "timeout") {
        await p.reload();
        await visible(p, "收尾中");
        await visible(p, "识别超时");
      } else last.release(`${a}末句`);
      await wait(() => state.scores.length === before + 1, "A evaluation");
      const first = state.scores[before];
      assert.equal(first.model, "original");
      assert.ok(first.system.includes("original criteria"));
      const expected = [a, `追问 ${a}`, spoken, `追问 ${spoken}`];
      if (timing !== "timeout") expected.push(`${a}末句`);
      assert.deepEqual(first.turns, expected);
      const A = (await history())[0].session_id;
      assert.equal((await detail(A)).score_status, "scoring");
      await visible(p.getByTestId("current-score"), "评分中");
      await p.evaluate(() => {
        window.allowed = true;
      });
      for (const kind of ["llm", "mic", "playback", "asr", "tts"])
        await check(p, kind);
      await click(p, "开始会话");
      await visible(p, "进行中 · 控制页");
      if (timing === "timeout") last.release("late A");
      await microphone(p);
      await voice(p, state, b);
      await click(p, "关闭麦克风");
      await answer(p, `${b}文字`);
      await click(p, "结束会话");
      await wait(() => state.scores.length === before + 2, "B evaluation");
      const second = state.scores[before + 1];
      const bTurns = [b, `追问 ${b}`, `${b}文字`, `追问 ${b}文字`];
      assert.deepEqual(second.turns, bTurns);
      assert.deepEqual(state.replies.slice(-4), [
        [a],
        [a, `追问 ${a}`, spoken],
        [b],
        [b, `追问 ${b}`, `${b}文字`],
      ]);
      second.release(result(100));
      const B = (await history())[0].session_id;
      assert.notEqual(A, B);
      // B is explicitly selected before A completes, including A's failure.
      await row(B).click();
      await expectSelection(B, "总分：100.0");
      first.release(result(timing === "flush" ? 0 : 120));
      await visible(row(A), timing === "flush" ? "总分 0.0" : "评分失败");
      await expectSelection(B, "总分：100.0");
      assert.equal(await selected.getByTestId("score-error").count(), 0);
      await row(A).click();
      const label = timing === "flush" ? "总分：0.0" : "评分失败";
      await expectSelection(A, label);
      await p.reload();
      await visible(p, "双工通道已连接");
      await expectSelection(A, label);
      if (timing === "timeout") {
        await visible(selected, "识别超时");
        assert.deepEqual((await detail(A)).finalization.missing, [
          { position: 1, reason: "timeout" },
        ]);
      } else assert.equal((await detail(A)).finalization.missing, undefined);
      assert.equal((await history()).length, count + 2);
      assert.deepEqual(
        (await detail(A)).messages.map((x) => x.text),
        expected,
      );
      assert.deepEqual(
        (await detail(B)).messages.map((x) => x.text),
        bTurns,
      );
      await p.setViewportSize({ width: 375, height: 812 });
      assert.ok(
        await p.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      );
      await p.setViewportSize({ width: 1200, height: 900 });
      if (timing !== "flush") {
        assert.equal((await detail(A)).score, null);
        await click(p, "重试评分");
        await wait(
          () => state.scores.length === before + 3,
          "retry evaluation",
        );
        const retry = state.scores[before + 2];
        assert.deepEqual(retry.turns, first.turns);
        assert.equal(retry.system, first.system);
        await expectSelection(A, "评分中");
        await row(B).click();
        retry.release(result(82));
        await visible(row(A), "总分 82.0");
        await expectSelection(B, "总分：100.0");
        assert.equal((await detail(A)).score_attempt, 2);
      }
      await click(p, "关闭历史详情");
      assert.equal((await detail(B)).score.overall, 100);
      assert.equal(state.scores.length, before + (timing === "flush" ? 2 : 3));
      console.log(
        "PASS",
        mode,
        timing,
        "A/B, barge-in, two tabs, reconnect, late score, history, 375px",
      );
    }
    assert.equal((await history()).length, 6);
    assert.equal(state.replies.length, 12);
    assert.equal(state.scores.length, 8);

    // A retry while another session is being edited must not affect its
    // control, text draft, readiness or transcript. Restart during scoring.
    await check(p, "llm");
    await click(p, "开始会话");
    await visible(p, "进行中 · 控制页");
    await answer(p, "interrupted");
    await click(p, "结束会话");
    await wait(() => state.scores.length === 9, "interrupted evaluation");
    const interrupted = (await history())[0].session_id;
    await row(interrupted).click();
    await expectSelection(interrupted, "评分中");
    await stop(core);
    state.scores[8].release(result(77));
    await visible(p, "重连中");
    core = spawn(`${scratch}/core`, [], { env, stdio: "ignore" });
    await visible(p, "双工通道已连接");
    await expectSelection(interrupted, "Core 重启中断了评分");
    await check(p, "llm");
    await click(p, "开始会话");
    await visible(p, "进行中 · 控制页");
    const draft = p.getByPlaceholder("输入消息…");
    await draft.fill("still active");
    await click(p, "重试评分");
    await wait(() => state.scores.length === 10, "interrupted retry");
    assert.deepEqual(state.scores[9].turns, state.scores[8].turns);
    state.scores[9].release(result(64));
    await expectSelection(interrupted, "总分：64.0");
    assert.equal(await draft.inputValue(), "still active");
    await visible(p, "进行中 · 控制页");
    assert.ok(await button(p, "发送").isEnabled());
    assert.equal(await p.getByTestId("transcript").innerText(), "（暂无对话）");
    await visible(p.getByTestId("check-llm"), "可用");
    assert.equal(await p.getByTestId("audio-error").count(), 0);
    await click(p, "关闭历史详情");
    await click(p, "结束会话");
    await visible(p.getByTestId("current-score"), "无需评分");
    assert.equal(state.scores.length, 10);
    assert.equal((await history()).length, 8);
    assert.deepEqual(errors, []);
    console.log(
      "PASS",
      mode,
      "restart during scoring, retry during next session, unsent draft, empty session",
    );
  } finally {
    state.recognition?.release("");
    for (const entry of state.scores) entry.release({});
    await ctx.close();
    await stop(vite);
    await stop(core);
    server.closeAllConnections();
    server.close();
  }
}

async function main() {
  execFileSync("go", ["build", "-o", `${scratch}/core`, "./cmd/core"], {
    cwd: `${project}/core`,
  });
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM_BIN,
    args: ["--autoplay-policy=no-user-gesture-required", "--mute-audio"],
  });
  try {
    console.log("Chromium", browser.version());
    for (const mode of ["opus", "pcm"]) await verify(browser, mode);
  } finally {
    await browser.close();
  }
}
main()
  .catch((e) => {
    console.error(e);
    process.exitCode = 1;
  })
  .finally(() => fs.rmSync(scratch, { recursive: true, force: true }));
