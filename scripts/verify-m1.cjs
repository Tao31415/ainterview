// Run from the repository root. Use a separate temporary Core and loopback
// provider for each audio format. No model credentials or device input needed.
const assert = require("node:assert/strict");
const http = require("node:http");
const {
  runBrowser,
  rerunOpening,
  wait,
  button,
  click,
  visible,
  check,
  savePractice,
} = require("./browser-fixture.cjs");

function gate() {
  let release;
  const promise = new Promise((resolve) => {
    release = resolve;
  });
  return { promise, release };
}

function provider({ detailedScores = false } = {}) {
  const state = {
    asr: [],
    scores: [],
    replies: [],
    prompts: [],
    openings: [],
    speech: [],
    requests: 0,
    models: [],
    auths: [],
  };
  const server = http.createServer(async (req, res) => {
    const buffers = [];
    for await (const chunk of req) buffers.push(chunk);
    const body = Buffer.concat(buffers);
    state.requests++;
    if (state.failMarker) {
      res
        .writeHead(401, { "Content-Type": "text/plain" })
        .end(state.failMarker);
      return;
    }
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
        if (pending.reject)
          return res
            .writeHead(401, { "Content-Type": "application/json" })
            .end('{"error":{"message":"synthetic-asr-diagnostic"}}');
      }
      res
        .writeHead(200, { "Content-Type": "application/json" })
        .end(JSON.stringify({ text }));
      return;
    }
    if (req.url === "/v1/audio/speech") {
      const input = JSON.parse(body).input;
      if (input !== "你好") {
        state.speech.push(input);
        if (state.rejectSpeech || state.rejectSegment === input)
          return res.writeHead(400).end();
        if (state.holdSegment?.text === input) await state.holdSegment.promise;
      }
      const audio = Buffer.alloc(
        24000 * 2 * (state.duration ?? (input.startsWith("首题") ? 1.4 : 3)),
      );
      for (let i = 0; i < audio.length / 2; i++)
        audio.writeInt16LE(Math.round(1400 * Math.sin(i * 0.13)), i * 2);
      res.writeHead(200, { "Content-Type": "audio/pcm" }).end(audio);
      return;
    }
    if (req.url !== "/v1/chat/completions") return res.writeHead(404).end();
    const request = JSON.parse(body);
    const { messages, model } = request;
    state.models.push(model);
    state.auths.push(req.headers.authorization ?? "");
    const system = messages[0].content;
    const turns = messages.slice(1).map((m) => m.content);
    if (state.interceptChat?.(request, res)) return;
    let content = "OK";
    if (system.includes("evaluator")) {
      const result = gate();
      const marker = "## Question index\n";
      const index = system.includes(marker)
        ? JSON.parse(system.slice(system.lastIndexOf(marker) + marker.length))
        : undefined;
      state.scores.push({ model, turns, system, index, request, ...result });
      const score = await result.promise;
      // Existing aggregate scenarios explicitly decline per-question judgments.
      // The evidence scenario exercises the raw response, including omissions.
      if (
        index &&
        !detailedScores &&
        !process.argv.includes("--evidence") &&
        !process.argv.includes("--compare") &&
        !process.argv.includes("--retake-deletion") &&
        !process.argv.includes("--rescore")
      ) {
        const evaluations = index.questions.flatMap((q) =>
          (score.dimensions ?? []).map(({ name }) => ({
            session_id: index.session_id,
            question_id: q.question_id,
            name,
            status: "insufficient_evidence",
            reason: "模拟服务仅提供整场分数。",
          })),
        );
        content = JSON.stringify({ ...score, evaluations });
      } else content = JSON.stringify(score);
    } else if (!turns.length) {
      const index = state.openings.length + 1;
      content = state.emptyOpening
        ? "  "
        : (state.question ??
          `首题 ${index} · ${system.includes("second interviewer") ? "乙" : "甲"}`);
      state.openings.push({ system, content });
      if (state.holdOpening) await state.holdOpening.promise;
    } else if (!system.includes("Reply with OK")) {
      state.replies.push(turns);
      state.prompts.push(system);
      content = state.reply?.(system, turns.at(-1)) ?? `追问 ${turns.at(-1)}`;
    }
    res.writeHead(200, { "Content-Type": "text/event-stream" });
    if (state.holdReply?.text === content) {
      res.write(
        `data: ${JSON.stringify({ choices: [{ delta: { content } }] })}\n\n`,
      );
      await state.holdReply.promise;
      res.end("data: [DONE]\n\n");
      return;
    }
    res.end(
      `data: ${JSON.stringify({ choices: [{ delta: { content } }] })}\n\ndata: [DONE]\n\n`,
    );
  });
  return {
    state,
    server,
    cleanup() {
      state.holdReply?.release();
      state.holdSegment?.release();
      state.holdOpening?.release();
      state.recognition?.release("");
      for (const pending of state.asr) pending.release("");
      for (const entry of state.scores) entry.release({});
    },
  };
}

function simulatedDevices() {
  if (location.protocol !== "http:") return;
  window.allowed = false;
  window.audioEvents = [];
  const Socket = window.WebSocket;
  window.WebSocket = class extends Socket {
    constructor(...args) {
      super(...args);
      if (!new URL(this.url).searchParams.has("reply_audio")) return;
      window.duplex = this;
      this.addEventListener("message", ({ data }) => {
        if (typeof data === "string") {
          const env = JSON.parse(data);
          if (env.type.startsWith("audio.")) window.audioEvents.push(env);
        } else window.lastPacket = data;
      });
    }
    send(data) {
      if (typeof data === "string" && data.startsWith("{")) {
        const env = JSON.parse(data);
        if (env.type?.startsWith("audio.")) window.audioEvents.push(env);
      }
      super.send(data);
    }
  };
  window.tracks = [];
  window.liveSources = new Set();
  window.stops = 0;
  const start = AudioBufferSourceNode.prototype.start;
  const stop = AudioBufferSourceNode.prototype.stop;
  AudioBufferSourceNode.prototype.start = function (...args) {
    if (window.failPlayback)
      throw new DOMException("blocked", "NotAllowedError");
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
    // Mark both sides of a configurable pause on the microphone sample clock.
    window.markedAnswer = (frequency, pause = 0.2) => {
      const t = audio.currentTime + 0.04;
      osc.frequency.value = frequency;
      gain.gain.setValueAtTime(0.3, t);
      gain.gain.setValueAtTime(0, t + 0.4);
      gain.gain.setValueAtTime(0.3, t + 0.4 + pause);
      gain.gain.setValueAtTime(0, t + 0.8 + pause);
    };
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
async function verifySentences(p, state, detail, restart) {
  const notice = p.getByTestId("reply-playback");
  const transcript = p.getByTestId("transcript");
  const resume = "从未播放段继续";
  const ready = async () => {
    await p.evaluate(() => {
      window.allowed = true;
    });
    for (const kind of ["llm", "mic", "playback", "asr", "tts"])
      await check(p, kind);
  };
  async function submit(value) {
    await p.evaluate(() => {
      window.audioEvents = [];
    });
    await p.getByPlaceholder("输入消息…").fill(value);
    await click(p, "发送");
    await visible(transcript, value);
  }
  async function played(want) {
    await p.waitForFunction(() =>
      window.audioEvents.some(
        ({ type, data }) =>
          (type === "audio.reply.status" || type === "audio.reply.end") &&
          data.result === "ready",
      ),
    );
    assert.deepEqual(
      await p.evaluate(() =>
        window.audioEvents
          .filter(
            (e) => e.type === "audio.playback" && e.data.result === "ready",
          )
          .map((e) => e.data.segment_index),
      ),
      want,
    );
    assert.equal(await p.evaluate(() => window.liveSources.size), 0);
  }
  state.duration = 0.32;
  await ready();
  await click(p, "开始会话");
  await visible(p.getByTestId("opening"), "首题播报完成");
  await visible(p.getByTestId("playback-mode"), "短句合成");
  const id = await p
    .getByTestId("active-practice")
    .getAttribute("data-session");
  assert.deepEqual(state.speech, ["首题 1 · 甲"]);
  await visible(p.getByTestId("duplex-mode"), "已开启");
  const segments = [
    "请比较 3.14 和 3.1。",
    "为什么？还有呢？举例。继续。",
    "请举例",
  ];
  const full = segments.join("");
  state.reply = () => full;
  state.holdSegment = { ...gate(), text: segments[1] };
  await submit("顺序");
  await wait(() => state.speech.length >= 3, "second segment");
  await p.waitForFunction(() =>
    window.audioEvents.some(
      (e) => e.type === "audio.playback" && e.data.result === "ready",
    ),
  );
  assert.deepEqual(state.speech.slice(1), segments.slice(0, 2));
  state.holdSegment.release();
  await played([1, 2, 3]);
  assert.deepEqual(state.speech.slice(1), segments);
  state.rejectSegment = segments[0];
  await submit("回退");
  await visible(notice, "整段播报");
  await played([1]);
  assert.deepEqual(state.speech.slice(-2), [segments[0], full]);
  state.rejectSegment = segments[1];
  await submit("继续");
  await button(p, resume).waitFor();
  const before = state.speech.length;
  assert.deepEqual(state.speech.slice(-2), segments.slice(0, 2));
  await p.reload();
  await button(p, resume).waitFor();
  assert.equal(state.speech.length, before);
  assert.equal(await p.evaluate(() => window.tracks.length), 0);
  state.rejectSegment = undefined;
  await click(p, resume);
  await played([2, 3]);
  assert.deepEqual(state.speech.slice(before), segments.slice(1));
  assert.equal(await p.evaluate(() => window.tracks.length), 0);
  assert.equal(
    (await detail(id)).messages.filter((m) => m.text === full).length,
    3,
  );
  await ready();
  await microphone(p);
  await p.evaluate(() => {
    window.failPlayback = true;
  });
  await submit("播放异常");
  await visible(notice, "无法确认播放边界");
  assert.equal(await button(p, resume).count(), 0);
  await p.evaluate(() => {
    window.failPlayback = false;
  });
  state.duration = 1;
  await submit("排队");
  await p.waitForFunction(
    () =>
      window.liveSources.size > 1 &&
      window.audioEvents.some((e) => e.type === "audio.progress"),
  );
  state.rejectSegment = segments[0];
  state.reply = () => segments[0];
  await submit("打断");
  await visible(notice, "语音合成失败");
  assert.ok(
    await p.evaluate(() => window.stops > 0 && !window.liveSources.size),
  );
  await p.evaluate(async () => {
    window.duplex.dispatchEvent(
      new MessageEvent("message", { data: window.lastPacket }),
    );
    await new Promise((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(resolve)),
    );
  });
  assert.equal(await p.evaluate(() => window.liveSources.size), 0);
  state.duration = 0.32;
  state.reply = () => full;
  state.rejectSegment = segments[1];
  await submit("重启");
  await button(p, resume).waitFor();
  const calls = state.speech.length;
  await restart();
  await visible(notice, "Core 已重启");
  assert.equal(await button(p, resume).count(), 0);
  assert.equal(state.speech.length, calls);
  await visible(p.getByTestId("playback-mode"), "短句合成");
  await click(p, "结束会话");
  await visible(p, "空闲");
  assert.equal(
    (await detail(id)).messages.filter((m) => m.text === "打断").length,
    1,
  );
}

async function verifyOpening(p, state, history, detail) {
  const transcript = p.getByTestId("transcript");
  const status = p.getByTestId("opening");
  const currentID = () =>
    p.getByTestId("active-practice").getAttribute("data-session");
  assert.deepEqual(await history(), []);
  assert.equal(state.openings.length, 0);
  state.emptyOpening = true;
  await click(p, "开始会话");
  await visible(status, "未返回首题");
  await visible(p.getByTestId("check-llm"), "未收到回复");
  const id = await currentID();
  assert.ok(id);
  assert.ok(await button(p, "发送").isDisabled());
  assert.ok(await button(p, "开启麦克风").isDisabled());
  assert.equal(await transcript.innerText(), "（暂无对话）");
  state.emptyOpening = false;
  await click(p, "重试开场");
  await visible(transcript, "首题 2 · 甲");
  assert.equal(await currentID(), id);
  assert.deepEqual(state.speech, []);
  await click(p, "结束会话");
  await visible(p.getByTestId("current-score"), "无需评分");
  assert.ok(await button(p, "开始会话").isDisabled());
  await check(p, "llm");
  assert.deepEqual(
    (await detail(id)).messages.map((x) => x.text),
    ["首题 2 · 甲"],
  );
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["mic", "playback", "asr", "tts"]) await check(p, kind);
  const tracks = await p.evaluate(() => window.tracks.length);
  await click(p, "仅文字开始");
  await visible(transcript, "首题 3 · 甲");
  assert.equal(await p.evaluate(() => window.tracks.length), tracks);
  assert.deepEqual(state.speech, []);
  await click(p, "结束会话");
  await visible(p, "空闲");
  state.rejectSpeech = true;
  await p.evaluate(() => {
    window.allowed = false;
  });
  await click(p, "开始会话");
  await visible(status, "语音合成失败");
  await visible(p.getByTestId("check-tts"), "未通过");
  await visible(p, "麦克风权限被拒绝");
  const voiceID = await currentID();
  await visible(transcript, "首题 4 · 甲");
  assert.ok(await button(p, "发送").isEnabled());
  state.rejectSpeech = false;
  await check(p, "tts");
  await p.evaluate(() => {
    window.failPlayback = true;
  });
  await click(p, "重试播报");
  await visible(status, "浏览器播放失败");
  await visible(p.getByTestId("check-tts"), "可用");
  await p.evaluate(() => {
    window.failPlayback = false;
  });
  await click(p, "重试播报");
  await p.waitForFunction(() => window.liveSources.size > 0);
  await visible(status, "播报中");
  await visible(status, "播报完成");
  assert.equal(await p.evaluate(() => window.liveSources.size), 0);
  assert.equal(await currentID(), voiceID);
  assert.deepEqual(state.speech, Array(3).fill("首题 4 · 甲"));
  await click(p, "开始会话");
  await p.reload();
  await visible(p, "进行中 · 控制页");
  await visible(transcript, "首题 4 · 甲");
  await click(p, "结束会话");
  await visible(p, "空闲");
  assert.equal(state.openings.length, 4);
  assert.equal(state.speech.length, 3);
  assert.deepEqual(
    (await detail(voiceID)).messages.map((x) => x.text),
    ["首题 4 · 甲"],
  );
  assert.equal(state.scores.length, 0);
  assert.equal((await history()).length, 3);

  // Disconnect after playback has begun. Reload must not re-open the mic
  // or replay this question. An explicit audio retry can be interrupted.
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["llm", "mic", "playback", "asr", "tts"])
    await check(p, kind);
  await click(p, "开始会话");
  const question = await expectOpening(p, state, 5);
  const interrupted = await currentID();
  await p.waitForFunction(() => window.liveSources.size > 0);
  await p.reload();
  await visible(status, "播报中断");
  assert.equal(await currentID(), interrupted);
  assert.equal(
    await p.evaluate(() => window.liveSources.size + window.tracks.length),
    0,
  );
  assert.equal(state.speech.length, 4);
  await click(p, "重试播报");
  await p.waitForFunction(() => window.liveSources.size > 0);
  await answer(p, "文字打断");
  assert.ok(
    await p.evaluate(() => window.stops > 0 && !window.liveSources.size),
  );
  await click(p, "开始会话");
  await click(p, "结束会话");
  await wait(() => state.scores.length === 1, "typed interruption");
  assert.deepEqual(state.scores[0].turns, [
    question,
    "文字打断",
    "追问 文字打断",
  ]);
  assert.equal(state.speech.length, 5);
  state.scores[0].release({
    overall: 85,
    dimensions: [{ name: "depth", score: 85 }],
  });
  await visible(p, "空闲");

  // The model is still generating. A text answer must not have to wait.
  await check(p, "llm");
  state.holdOpening = gate();
  await click(p, "开始会话");
  await wait(() => state.openings.length === 6, "held opening");
  assert.ok(await button(p, "开场中").isDisabled());
  await answer(p, "先说一句");
  await visible(status, "已跳过首题");
  state.holdOpening.release();
  await click(p, "结束会话");
  await wait(() => state.scores.length === 2, "skipped question");
  assert.deepEqual(state.scores[1].turns, ["先说一句", "追问 先说一句"]);
  state.scores[1].release({
    overall: 86,
    dimensions: [{ name: "depth", score: 86 }],
  });
  assert.equal((await history()).length, 5);
}

async function expectOpening(p, state, number, label = "甲") {
  const question = `首题 ${number} · ${label}`;
  await visible(p.getByTestId("transcript"), question);
  assert.equal(state.openings.length, number);
  const prompt = state.openings[number - 1].system;
  assert.match(
    prompt,
    label === "甲" ? /original interviewer/ : /second interviewer/,
  );
  assert.ok(
    prompt.endsWith(label === "甲" ? "original question" : "second question"),
  );
  return question;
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
  const firstQuestion = await expectOpening(p, state, 1);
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
  assert.deepEqual(first.turns, [
    firstQuestion,
    "A1",
    "追问 A1",
    "A2",
    "追问 A2",
  ]);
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
  const nextQuestion = await expectOpening(p, state, 2, "乙");
  await answer(p, "B1");
  await click(p, "结束会话");
  await wait(() => state.scores.length === 2, "B evaluation");
  const last = state.scores[1];
  assert.match(state.prompts[2], /second interviewer/);
  assert.match(state.prompts[2], /second question/);
  assert.match(last.system, /second criteria/);
  assert.doesNotMatch(last.system, /edited|original/);
  assert.deepEqual(last.turns, [nextQuestion, "B1", "追问 B1"]);
  last.release({ overall: 92, dimensions: [{ name: "clarity", score: 92 }] });
  await visible(p.getByTestId("current-score"), "总分：92.0");
  await selection.selectOption(original);
  await rerunOpening(p);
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

async function verifyContext(p, state, history, detail, restart) {
  const bank = p.getByTestId("practice-config").getByLabel("题目库");
  await bank.fill("题".repeat(4100));
  await savePractice(p, "PUT");
  await click(p, "开始会话");
  await visible(p.getByTestId("context-error"), "开场提示超过");
  await visible(p.getByTestId("check-llm"), "可用");
  assert.equal(state.openings.length, 0);
  assert.deepEqual(await history(), []);

  await bank.fill("original question");
  await savePractice(p, "PUT");
  await click(p, "开始会话");
  const opening = await expectOpening(p, state, 1);
  assert.equal(await p.getByTestId("context-error").count(), 0);
  const transcript = p.getByTestId("transcript");
  const id = await p
    .getByTestId("active-practice")
    .getAttribute("data-session");
  const savedTexts = async () => (await detail(id)).messages.map((m) => m.text);
  const condition = "必须仅用离线节点甲七。";
  const first = "项目背景🍎。".repeat(2400) + condition;
  const recall = "最初的限制是什么";
  const expected = [opening, first, "请解释取舍"];
  // A rendered delta can still be interrupted. Only committed messages
  // survive a reload or Core restart and belong in the next prompt.
  const committed = async () => {
    await wait(
      async () => (await savedTexts()).length >= expected.length,
      "committed conversation",
    );
    assert.deepEqual(await savedTexts(), expected);
  };
  state.reply = (system, text) => {
    if (text === recall && system.includes(condition))
      return "追问 离线节点甲七";
    if (text.length > 500) return "请解释取舍";
    return `追问 ${text}`;
  };
  const sendText = async (value) => {
    await p.getByPlaceholder("输入消息…").fill(value);
    await click(p, "发送");
  };
  await sendText(first);
  await visible(transcript, "请解释取舍");
  await committed();
  assert.equal(
    await transcript.locator(".turn-user .turn-text").first().textContent(),
    first,
  );
  assert.equal(state.replies[0].length, 1);
  assert.ok(state.replies[0][0].endsWith("…"));
  assert.equal([...(state.prompts[0] + state.replies[0][0])].length, 8192);
  const ask = async (count) => {
    // Make the visible delta precede the commit on the last turn before restart.
    const reply = "追问 离线节点甲七";
    const hold = count === 2 ? { ...gate(), text: reply } : undefined;
    state.holdReply = hold;
    await sendText(recall);
    await wait(
      async () =>
        (await transcript.getByText(reply, { exact: true }).count()) === count,
      "context-aware reply",
    );
    expected.push(recall);
    if (hold) {
      assert.deepEqual(await savedTexts(), expected);
      hold.release();
    }
    expected.push(reply);
    await committed();
    assert.ok(state.prompts.at(-1).includes(condition));
    assert.ok(!state.replies.at(-1).includes(first));
  };
  await ask(1);
  await p.reload();
  await visible(p, "进行中 · 控制页");
  await ask(2);
  await restart();
  await visible(p, "进行中 · 控制页");
  await ask(3);
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["llm", "mic", "playback", "asr", "tts"])
    await check(p, kind);
  await microphone(p);
  await voice(p, state, "语音补充甲");
  assert.ok(state.prompts.at(-1).includes(condition));
  assert.equal(state.openings.length, 1);
  await click(p, "结束会话");
  await wait(() => state.scores.length === 1, "full A score input");
  const saved = [...expected, "语音补充甲", "追问 语音补充甲"];
  assert.deepEqual(state.scores[0].turns, saved);
  const result = { overall: 83, dimensions: [{ name: "depth", score: 83 }] };
  state.scores[0].release(result);
  await visible(p.getByTestId("current-score"), "总分：83.0");
  const sessions = await history();
  assert.equal(sessions.length, 1);
  assert.deepEqual(
    (await detail(sessions[0].session_id)).messages.map((m) => m.text),
    saved,
  );

  await click(p, "仅文字开始");
  const next = await expectOpening(p, state, 2);
  await answer(p, recall);
  assert.deepEqual(state.replies.at(-1), [next, recall]);
  assert.equal(state.prompts.at(-1), state.prompts[0]);
  for (const [i, turns] of state.replies.entries()) {
    const prompt = state.prompts[i] + turns.join("");
    assert.ok([...prompt].length <= 8192 && !prompt.includes("�"));
  }
  await click(p, "结束会话");
  await wait(() => state.scores.length === 2, "isolated B score input");
  assert.deepEqual(state.scores[1].turns, [next, recall, `追问 ${recall}`]);
  state.scores[1].release(result);
  await visible(p.getByTestId("current-score"), "总分：83.0");
  assert.equal((await history()).length, 2);
}

async function verify({
  p,
  mode,
  state,
  history,
  detail,
  restart,
  url,
  dataDir,
  configPath,
}) {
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
  if (process.argv.includes("--config-save")) {
    return require("./config-save.cjs")({
      p,
      mode,
      state,
      restart,
      url,
      dataDir,
      configPath,
    });
  }
  if (
    process.argv.includes("--compare") ||
    process.argv.includes("--retake-deletion")
  ) {
    return require("./comparison.cjs")({
      history,
      dataDir,
      p,
      mode,
      state,
      detail,
      row,
      restart,
      gate,
      microphone,
      result,
    });
  }
  if (process.argv.includes("--retake")) {
    return require("./retake.cjs")({
      p,
      mode,
      state,
      history,
      detail,
      row,
      restart,
      gate,
      result,
    });
  }
  if (process.argv.includes("--rescore")) {
    return require("./rescore.cjs")({
      p,
      mode,
      state,
      history,
      detail,
      row,
      restart,
      dataDir,
      gate,
      microphone,
      result,
      answer,
    });
  }
  if (process.argv.includes("--delivery")) {
    return require("./delivery.cjs")({
      p,
      mode,
      state,
      history,
      detail,
      row,
      restart,
      dataDir,
      gate,
      microphone,
      result,
    });
  }
  if (process.argv.includes("--evidence")) {
    return require("./question-evidence.cjs")({
      p,
      mode,
      state,
      history,
      detail,
      row,
      restart,
      dataDir,
      gate,
      microphone,
      result,
    });
  }
  if (process.argv.includes("--reports")) {
    return require("./score-reports.cjs").verifyReports({
      p,
      mode,
      state,
      history,
      detail,
      row,
      restart,
      dataDir,
      answer,
      result,
    });
  }
  const audio = process.argv.includes("--answer-audio");
  const exporting =
    process.argv.includes("--export") || process.argv.includes("--deletion");
  if (audio || exporting || process.argv.includes("--review")) {
    const run = audio ? require("./answer-audio.cjs") : require("./review.cjs");
    await run({
      exporting,
      dataDir,
      p,
      mode,
      state,
      history,
      detail,
      restart,
      url,
      gate,
      check,
      click,
      wait,
      visible,
      microphone,
      result,
      row,
    });
    return;
  }
  if (process.argv.includes("--sentences")) {
    await verifySentences(p, state, detail, restart);
    console.log(
      "PASS",
      mode,
      "sentence order, fallback, manual resume across reload, unknown playback, queue cancellation, stale packet, Core restart",
    );
    return;
  }
  if (process.argv.includes("--opening")) {
    await verifyOpening(p, state, history, detail);

    console.log(
      "PASS",
      mode,
      "opening retry, text override, denied mic, TTS and playback retries, natural end, reload, no scoring, mid-play disconnect, text interruptions",
    );
    return;
  }
  if (process.argv.includes("--context")) {
    await verifyContext(p, state, history, detail, restart);

    console.log(
      "PASS",
      mode,
      "opening budget, Chinese text, recall, reload, restart, voice, full history, scoring, isolation",
    );
    return;
  }
  if (process.argv.includes("--practice")) {
    await verifyPractice(p, state, history, detail, row, restart);

    console.log(
      "PASS",
      mode,
      "practice snapshots, failed save, edit, switch, restart, voice, prompt, score, rerun, history, 375px",
    );
    return;
  }
  const other = await p.context().newPage();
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
    const questionA = await expectOpening(p, state, count + 1);
    await click(other, "开始会话");
    await visible(other, "进行中 · 只读");
    assert.ok(await button(other, "结束会话").isDisabled());
    assert.ok(await button(other, "发送").isDisabled());
    await click(p, "开始会话");
    await answer(p, a);
    await p.evaluate(() => {
      window.allowed = true;
    });
    for (const kind of ["mic", "playback", "asr", "tts"]) await check(p, kind);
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
    const expected = [questionA, a, `追问 ${a}`, spoken, `追问 ${spoken}`];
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
    const questionB = await expectOpening(p, state, count + 2);
    await p.waitForFunction(
      () =>
        window.liveSources.size > 0 &&
        window.tracks.some((t) => t.readyState === "live"),
    );
    await visible(p.getByTestId("opening"), "播报中");
    const stoppedBefore = await p.evaluate(() => window.stops);
    await voice(p, state, b);
    assert.ok(
      await p.evaluate((n) => window.stops > n, stoppedBefore),
      "barge-in must stop the opening",
    );
    assert.doesNotMatch(
      await p.getByTestId("transcript").innerText(),
      /A-|已触发|late A/,
    );
    await click(p, "关闭麦克风");
    await answer(p, `${b}文字`);
    await click(p, "结束会话");
    await wait(() => state.scores.length === before + 2, "B evaluation");
    const second = state.scores[before + 1];
    const bTurns = [questionB, b, `追问 ${b}`, `${b}文字`, `追问 ${b}文字`];
    assert.deepEqual(second.turns, bTurns);
    assert.deepEqual(state.replies.slice(-4), [
      [questionA, a],
      [questionA, a, `追问 ${a}`, spoken],
      [questionB, b],
      [questionB, b, `追问 ${b}`, `${b}文字`],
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
      await wait(() => state.scores.length === before + 3, "retry evaluation");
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
  await expectOpening(p, state, 7);
  await answer(p, "interrupted");
  await click(p, "结束会话");
  await wait(() => state.scores.length === 9, "interrupted evaluation");
  const interrupted = (await history())[0].session_id;
  await row(interrupted).click();
  await expectSelection(interrupted, "评分中");
  await restart(() => state.scores[8].release(result(77)));
  await expectSelection(interrupted, "Core 重启中断了评分");
  await check(p, "llm");
  await click(p, "开始会话");
  await visible(p, "进行中 · 控制页");
  const finalQuestion = await expectOpening(p, state, 8);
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
  assert.deepEqual(
    await p.getByTestId("transcript").locator(".turn-text").allInnerTexts(),
    [finalQuestion],
  );
  await visible(p.getByTestId("check-llm"), "可用");
  assert.equal(await p.getByTestId("audio-error").count(), 0);
  await click(p, "关闭历史详情");
  await click(p, "结束会话");
  await visible(p.getByTestId("current-score"), "无需评分");
  assert.equal(state.scores.length, 10);
  assert.equal((await history()).length, 8);

  console.log(
    "PASS",
    mode,
    "restart during scoring, retry during next session, unsent draft, interviewer-only session",
  );
}
module.exports = { provider, simulatedDevices, gate, microphone };

if (require.main === module)
  runBrowser({
    provider,
    devices: simulatedDevices,
    run: verify,
    seed: process.argv.includes("--reports")
      ? require("./score-reports.cjs").seed
      : undefined,
    playback: process.argv.includes("--sentences") ? "sentence" : "whole",
    configDir: process.argv.includes("--config-save") ? "config" : undefined,
  }).catch((e) => {
    console.error(e);
    process.exitCode = 1;
  });
