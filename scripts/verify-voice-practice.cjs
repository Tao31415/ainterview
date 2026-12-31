// #55: no page audio override. Exercise the browser's selected wire format,
// a real Core and the same local speech and scoring services as the M1 suite.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {
  runBrowser,
  wait,
  button,
  click,
  visible,
  check,
} = require("./browser-fixture.cjs");
const {
  provider,
  simulatedDevices,
  gate,
  microphone,
} = require("./verify-m1.cjs");

const kinds = ["llm", "mic", "playback", "asr", "tts"];
const row = (p, key) => p.getByTestId(`check-${key}`);
const current = (p) =>
  p.getByTestId("active-practice").getAttribute("data-session");
const transcript = (p) => p.getByTestId("transcript").locator(".turn-text");
const reply = (text) => `追问 ${text}`;

function seed(dir, base_url) {
  const service = { provider: "openai", base_url, model: "local" };
  fs.writeFileSync(
    path.join(dir, "config.yaml"),
    JSON.stringify({
      llm: service,
      asr: service,
      tts: { ...service, voice: "local", format: "pcm", sample_rate: 24000 },
      vad: { threshold: 500, silence_ms: 600, sample_rate: 16000 },
      interview: {
        persona: "original interviewer",
        rubric: [{ name: "depth", weight: 1, criteria: "original criteria" }],
        question_bank: ["original question"],
      },
    }),
  );
}

function observe(p, state) {
  const incoming = [];
  const outgoing = [];
  state.up = [];
  state.down = [];
  state.events = (type) =>
    incoming.filter((e) => e.type === type).map((e) => e.data);
  state.sent = (type) =>
    outgoing.filter((e) => e.type === type).map((e) => e.data);
  p.on("websocket", (socket) => {
    const url = new URL(socket.url());
    if (url.pathname !== "/ws") return;
    socket.on("framesent", ({ payload }) => {
      if (typeof payload === "string") outgoing.push(JSON.parse(payload));
      else state.up.push(payload.length);
    });
    socket.on("framereceived", ({ payload }) => {
      if (typeof payload === "string") {
        const env = JSON.parse(payload);
        if (env.type === "hello") state.format = url.searchParams.get("audio");
        incoming.push(env);
      } else {
        // Only retain frame metadata. Opening audio has no reply header.
        state.down.push({
          size: payload.length,
          reply: payload.length >= 8 ? payload.readUInt32BE(0) : null,
          segment: payload.length >= 8 ? payload.readUInt32BE(4) : null,
        });
      }
    });
  });
}

async function ready(p, failed) {
  for (const key of kinds) {
    const status = await row(p, key).locator(".check-state").innerText();
    assert.equal(status, key === failed ? "未通过" : "可用", key);
  }
}

async function released(p) {
  assert.ok(
    await p.evaluate(
      () =>
        window.tracks.length > 0 &&
        window.tracks.every((t) => t.readyState === "ended") &&
        window.liveSources.size === 0,
    ),
  );
}

async function textToVoice({ p, mode, state, history }) {
  const { events, sent } = state;
  await wait(() => events("session.snapshot").length === 1, "idle snapshot");
  assert.equal(new URL(p.url()).searchParams.has("audio"), false);
  assert.equal(state.format, mode === "pcm" ? "pcm" : null);
  assert.equal(events("hello")[0].reply_audio, 1);
  assert.equal(
    await p.evaluate(
      () =>
        [
          window.AudioEncoder,
          window.AudioDecoder,
          window.AudioData,
          window.EncodedAudioChunk,
        ].filter(Boolean).length,
    ),
    mode === "pcm" ? 0 : 4,
  );
  assert.equal(state.requests, 0);
  await p.evaluate(() => {
    window.resumeAudio = AudioContext.prototype.resume;
    AudioContext.prototype.resume = async () => {
      throw new DOMException("blocked", "NotAllowedError");
    };
  });
  await click(p, "检查麦克风");
  await visible(row(p, "mic"), "麦克风权限被拒绝");
  await click(p, "检查播放");
  await visible(row(p, "playback"), "请允许网站播放声音");
  await check(p, "llm");
  await click(p, "开始会话");
  await visible(p.getByTestId("opening"), "首题已就绪");
  const id = await current(p);
  assert.ok(id);
  const text = "先用文字回答";
  const turns = [state.openings[0].content, text, reply(text)];
  await p.getByPlaceholder("输入消息…").fill(text);
  await click(p, "发送");
  await wait(() => events("llm.done").length === 1, "text follow-up");
  await visible(p.getByTestId("transcript"), reply(text));
  assert.deepEqual(sent("chat.send"), [{ text, text_only: true }]);
  assert.equal(state.requests, 3); // Chat check, opening, follow-up.
  assert.deepEqual(state.speech, []);
  assert.deepEqual(state.asr, []);
  assert.deepEqual(await transcript(p).allTextContents(), turns);
  assert.ok(await button(p, "开启麦克风").isDisabled());
  await p.evaluate(() => {
    window.allowed = true;
    AudioContext.prototype.resume = window.resumeAudio;
  });
  for (const key of ["mic", "playback", "asr", "tts"]) {
    assert.ok(await button(p, "开启麦克风").isDisabled());
    await check(p, key);
    assert.equal(await current(p), id);
    await released(p);
  }
  await ready(p);
  assert.ok(await button(p, "开启麦克风").isEnabled());
  assert.equal(await p.evaluate(() => window.tracks.length), 1);
  assert.deepEqual(
    sent("provider.check").map((d) => d.kind),
    ["llm", "asr", "tts"],
  );
  assert.equal(state.requests, 5);
  assert.equal(state.scores.length, 0);
  assert.deepEqual(await history(), []);
  assert.deepEqual(await transcript(p).allTextContents(), turns);
  assert.equal(sent("session.start").length, 1);
  assert.equal(sent("session.start")[0].opening_mode, "text");
  assert.equal(state.up.length + state.down.length, 0);
  console.log(
    "PASS",
    mode,
    "automatic format, denied devices, typed answer, same-session checks without capture or playback of model samples",
  );

  await microphone(p);
  await wait(() => state.up.length > 0, "microphone uplink");
  const spoken = "再用语音补充";
  state.recognition = gate();
  state.recognition.release(spoken);
  await p.evaluate(() => window.markedAnswer(440));
  await p.waitForFunction(() => window.liveSources.size > 0);
  await wait(() => events("audio.reply.end").length === 1, "downlink complete");
  const [answer] = events("asr.result");
  assert.ok(answer.reply_id > 0);
  assert.deepEqual(events("asr.result"), [
    { session_id: id, reply_id: answer.reply_id, text: spoken },
  ]);
  assert.deepEqual(
    events("llm.done").map((e) => e.reply_id),
    [events("chat.accepted")[0].reply_id, answer.reply_id],
  );
  assert.equal(
    events("llm.delta")
      .filter((e) => e.reply_id === answer.reply_id)
      .map((e) => e.text)
      .join(""),
    reply(spoken),
  );
  assert.deepEqual(state.replies, [turns.slice(0, 2), [...turns, spoken]]);
  assert.equal(state.asr.length, 1);
  assert.deepEqual(state.speech, [reply(spoken)]);
  assert.ok(
    state.up.every((size) =>
      mode === "pcm" ? size === 1920 : size > 0 && size < 1920,
    ),
  );
  assert.ok(state.down.length > 0);
  for (const packet of state.down) {
    assert.ok(packet.size > 8);
    assert.equal(packet.reply, answer.reply_id);
    assert.equal(packet.segment, 1);
    if (mode === "pcm") assert.equal(packet.size % 2, 0);
  }
  turns.push(spoken, reply(spoken));
  assert.deepEqual(await transcript(p).allTextContents(), turns);
  assert.equal(await current(p), id);
  assert.equal(sent("session.start").length, 1);
  assert.deepEqual(events("error"), []);
  await click(p, "结束会话");
  await visible(p, "空闲");
  await released(p);
  assert.ok(
    await p.evaluate(() => window.stops > 0),
    "end must stop scheduled audio",
  );
  assert.deepEqual(sent("session.end"), [{ session_id: id }]);
  assert.equal(events("session.idle")[0].session_id, id);
  console.log(
    "PASS",
    mode,
    "one transcription, one follow-up, framed playback, stop and release",
  );
  return { id, turns, sources: ["text", "voice"] };
}

async function scoreAndReload(
  { p, mode, state, history, detail },
  session,
  ids,
) {
  const { id, turns, sources } = session;
  await wait(() => state.scores.length === ids.length, "one score per session");
  const score = state.scores.at(-1);
  assert.deepEqual(score.turns, turns);
  assert.equal(score.index.session_id, id);
  const overall = 80 + ids.length;
  score.release({ overall, dimensions: [{ name: "depth", score: overall }] });
  await visible(p.getByTestId("current-score"), `总分：${overall}.0`);
  const calls = state.requests;
  await p.reload();
  await visible(p, "双工通道已连接");
  assert.deepEqual(
    (await history()).map((item) => item.session_id),
    ids,
  );
  const saved = await detail(id);
  assert.equal(saved.session_id, id);
  assert.deepEqual(
    saved.messages.map((m) => [m.role, m.text]),
    turns.map((text, i) => [i % 2 ? "user" : "assistant", text]),
  );
  const answers = saved.messages.filter((m) => m.role === "user");
  assert.deepEqual(
    saved.review.answers.map((a) => [a.message_id, a.source]),
    answers.map((m, i) => [m.id, sources[i]]),
  );
  assert.equal(saved.reports.length, 1);
  assert.deepEqual(
    saved.reports[0].answer_message_ids,
    answers.map((m) => m.id),
  );
  for (const [i, answer] of answers.entries()) {
    if (sources[i] === "voice") {
      assert.equal(answer.audio.status, "ready");
      assert.equal(answer.audio.sample_rate, 16000);
      assert.ok(answer.audio.end_sample > answer.audio.start_sample);
    } else assert.equal(answer.audio?.sample_rate, undefined);
  }
  await p.locator(`button.history-item[title="会话 ${id}"]`).click();
  const selected = p.getByTestId("history-detail");
  await visible(selected, `历史会话 ${id}`);
  await click(selected, "完整原文");
  const items = selected.locator(".history-messages > li > p");
  await items.first().waitFor();
  assert.deepEqual(await items.allInnerTexts(), turns);
  await click(p, "关闭历史详情");
  assert.equal(state.requests, calls);
  console.log(
    "PASS",
    mode,
    "session",
    ids.length,
    "score inputs, saved turns, recording ownership and history after reload",
  );
  return saved;
}

async function failures({ p, mode, state, history }) {
  const { events, sent } = state;
  const errors = events("error").length;
  const speech = state.speech.length;
  const asr = state.asr.length;
  const replies = state.replies.length;
  const packets = state.down.length;
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const key of kinds) await check(p, key);
  await ready(p);
  await released(p);
  state.duration = 0.32;
  state.rejectSpeech = true;
  await click(p, "开始会话");
  await visible(p.getByTestId("opening"), "语音合成失败");
  const id = await current(p);
  const question = state.openings.at(-1).content;
  const turns = [question];
  async function recover(kind, prompt) {
    await visible(row(p, kind), prompt);
    await ready(p, kind);
    const failure = events("error").at(-1);
    assert.equal(failure.kind, kind);
    assert.equal(failure.session_id, id);
    assert.ok(failure.message.includes(prompt));
    assert.equal(await current(p), id);
    assert.deepEqual(await transcript(p).allTextContents(), turns);
    const calls = state.requests;
    const checks = sent("provider.check").length;
    await check(p, kind);
    await ready(p);
    assert.equal(state.requests, calls + 1);
    assert.deepEqual(sent("provider.check").slice(checks), [{ kind }]);
    assert.deepEqual(await transcript(p).allTextContents(), turns);
  }
  state.rejectSpeech = false;
  await recover("tts", "服务拒绝了请求");
  await click(p, "重试播报");
  await visible(p.getByTestId("opening"), "首题播报完成");
  assert.equal(state.openings.length, 2);
  assert.deepEqual(state.speech.slice(speech), [question, question]);
  assert.deepEqual(await transcript(p).allTextContents(), turns);
  await click(p, "关闭麦克风");
  await released(p);
  const text = "故障前已保存";
  await p.getByPlaceholder("输入消息…").fill(text);
  await click(p, "发送");
  await visible(p.getByTestId("transcript"), reply(text));
  await wait(
    () => events("llm.done").some((e) => e.session_id === id),
    "saved text",
  );
  turns.push(text, reply(text));
  await microphone(p);
  const count = state.up.length;
  await wait(() => state.up.length > count, "fresh uplink");
  const voicePackets = state.down.length;
  assert.ok(voicePackets > packets, "opening retry produced no audio");

  async function speak(text) {
    const before = state.asr.length;
    state.recognition = { ...gate(), reject: !text };
    await p.evaluate(() => window.markedAnswer(880));
    await wait(() => state.asr.length > before, "speech after silence");
    assert.equal(state.asr.length, before + 1);
    state.recognition.release(text);
  }
  await speak(null);
  await recover("asr", "认证未通过");
  assert.equal(state.replies.length, replies + 1);
  assert.equal(state.speech.length, speech + 2);
  assert.equal(state.down.length, voicePackets);

  const spoken = "回答保留，播报失败";
  state.rejectSpeech = true;
  await speak(spoken);
  await visible(p.getByTestId("reply-playback"), "语音合成失败");
  turns.push(spoken, reply(spoken));
  state.rejectSpeech = false;
  await recover("tts", "服务拒绝了请求");
  assert.equal(state.down.length, voicePackets);
  assert.equal(
    events("error").at(-1).reply_id,
    events("asr.result").at(-1).reply_id,
  );

  const next = "恢复后的语音回答";
  await speak(next);
  turns.push(next, reply(next));
  await wait(
    () =>
      events("audio.reply.status").some(
        (e) => e.session_id === id && e.result === "ready",
      ),
    "playback acknowledgement",
  );
  await ready(p);
  assert.deepEqual(await transcript(p).allTextContents(), turns);
  assert.deepEqual(state.speech.slice(speech + 2), [
    reply(spoken),
    reply(next),
  ]);
  assert.deepEqual(state.replies.slice(replies), [
    turns.slice(0, 2),
    turns.slice(0, 4),
    turns.slice(0, 6),
  ]);
  assert.equal(state.asr.length, asr + 3);
  assert.equal((await history()).length, 1);
  console.log(
    "PASS",
    mode,
    "isolated opening, recognition and reply failures, single retries and confirmed playback",
  );

  // End while speaking. The flushed ASR request still belongs to this
  // connection, even though recording has already stopped.
  state.recognition = { ...gate(), reject: true };
  const bargeCount = events("barge-in").length;
  await p.evaluate(() => window.speak());
  await wait(
    () =>
      events("barge-in").at(-1)?.session_id === id &&
      events("barge-in").length > bargeCount,
    "last speech onset",
  );
  await click(p, "结束会话");
  await visible(p, "收尾中");
  await released(p);
  await wait(() => state.asr.length === asr + 4, "flushed ASR");
  state.recognition.release(null);
  await visible(p, "空闲");
  await visible(row(p, "asr"), "认证未通过");
  await ready(p, "asr");
  assert.deepEqual(
    events("error")
      .slice(errors)
      .map((e) => [e.session_id, e.kind]),
    [
      [id, "tts"],
      [id, "asr"],
      [id, "tts"],
      [id, "asr"],
    ],
  );
  assert.doesNotMatch(
    JSON.stringify(events("error")) + (await p.locator("body").innerText()),
    /synthetic-asr-diagnostic/,
  );
  await check(p, "asr");
  await ready(p);
  console.log(
    "PASS",
    mode,
    "failure during finalization, no raw diagnostic, check recovered",
  );
  return { id, turns, sources: ["text", "voice", "voice"] };
}

async function verify(fixture) {
  const first = await textToVoice(fixture);
  const saved = await scoreAndReload(fixture, first, [first.id]);
  assert.equal(saved.finalization.missing, undefined);
  const second = await failures(fixture);
  assert.notEqual(first.id, second.id);
  const result = await scoreAndReload(fixture, second, [second.id, first.id]);
  assert.deepEqual(result.finalization.missing, [
    { before_end: true, position: 2, reason: "recognition_failed" },
    { position: 1, reason: "recognition_failed" },
  ]);
  assert.deepEqual(await fixture.detail(first.id), saved);
  assert.equal(fixture.state.scores.length, 2);
  console.log(
    "PASS",
    fixture.mode,
    "two recorded gaps, first session unchanged",
  );
}

runBrowser({
  provider,
  autoAudio: true,
  devices: simulatedDevices,
  seed,
  observe,
  prepare: (p) => visible(p, "双工通道已连接"),
  run: verify,
}).catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
