// Browser verification for #36. Only synthetic input in the fixture's
// per-codec temporary Core directory is used, including for file damage.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const { meter, observe, verifyMarker } = require("./audio-meter.cjs");

module.exports = async function verifyAnswerAudio({
  p,
  mode,
  state,
  history,
  detail,
  restart,
  dataDir,
  gate,
  check,
  click,
  wait,
  visible,
  microphone,
  result,
  row,
}) {
  const panel = p.getByTestId("review");
  const question = "请介绍一次项目经历。";
  const answer = "同一段转录。";
  const extra = "文字补充。";
  state.question = `<q>${question}</q>`;
  const changeRate = async (rate) => {
    const config = await (
      await p.request.get(new URL("/config", p.url()).href)
    ).json();
    config.vad.sample_rate = rate;
    const response = await p.request.put(new URL("/config", p.url()).href, {
      data: config,
    });
    assert.equal(response.status(), 200);
  };
  const record = async (hz, index) => {
    await p.evaluate(() => {
      window.allowed = true;
    });
    for (const k of ["llm", "mic", "playback", "asr", "tts"]) await check(p, k);
    await microphone(p);
    state.recognition = gate();
    await p.evaluate((freq) => window.markedAnswer(freq), hz);
    await wait(() => state.asr.length === index, "marked speech");
    return state.recognition;
  };
  await click(p, "开始会话");
  await visible(p.getByTestId("transcript"), question);
  const id = await p
    .getByTestId("active-practice")
    .getAttribute("data-session");
  const first = await record(440, 1);
  // Keep the first request in flight across the control-page reconnect.
  await changeRate(24000);
  await p.reload();
  await visible(p, "进行中 · 控制页");
  assert.equal(
    await p.getByTestId("active-practice").getAttribute("data-session"),
    id,
  );
  const second = await record(880, 2);
  await click(p, "关闭麦克风");
  await p.getByPlaceholder("输入消息…").fill(extra);
  await click(p, "发送");
  await click(p, "结束会话");
  await visible(p, "还有 2 段语音等待识别");
  second.release(answer);
  await visible(p, "还有 1 段语音等待识别");
  first.release(answer);
  await wait(() => state.scores.length === 1, "ordered scoring");
  assert.deepEqual(state.scores[0].turns, [question, answer, answer, extra]);
  state.scores[0].release(result(84));
  await visible(p.getByTestId("current-score"), "总分：84.0");
  const before = await detail(id);
  assert.equal((await history()).length, 1);
  const [q, a, b, text] = before.messages;
  assert.equal(q.audio, undefined);
  assert.equal(text.audio, undefined);
  assert.ok(a.audio.end_sample < b.audio.start_sample);
  for (const [m, rate] of [
    [a, 16000],
    [b, 24000],
  ]) {
    assert.equal(m.audio.status, "ready");
    assert.equal(m.audio.sample_rate, rate);
    const duration = (m.audio.end_sample - m.audio.start_sample) / rate;
    assert.ok(
      duration >= 0.92 && duration < 1.12,
      `unexpected boundaries ${duration}`,
    );
  }
  await changeRate(8000);
  await restart();
  await p.reload();
  await row(id).click();
  await visible(p.getByTestId("history-detail"), "总分：84.0");
  assert.deepEqual(await detail(id), before);
  await p.evaluate(observe, `(${meter.toString()})()`);
  const cell = (m) => panel.locator(`[data-answer="${m.id}"]`);
  const play = (m) => click(cell(m), "回听原声");
  const playing = (m) => cell(m).getByRole("button", { name: "停止回听" });
  const live = () => p.evaluate(() => window.liveSources.size);
  const listen = async (m, hz) => {
    await play(m);
    await playing(m).waitFor();
    await playing(m).waitFor({ state: "hidden" });
    assert.equal(await live(), 0);
    return verifyMarker(await p.evaluate(() => window.rendered.at(-1)), hz);
  };
  assert.equal(await panel.locator(".answer-audio").count(), 2);
  assert.equal(await cell(text).locator(".answer-audio").count(), 0);
  await p.setViewportSize({ width: 375, height: 812 });
  assert.ok(
    await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
  );
  const measured = [await listen(a, 440), await listen(b, 880)];
  console.log("PASS", mode, "rendered output", measured);
  await p.setViewportSize({ width: 1200, height: 900 });
  await play(a);
  await playing(a).waitFor();
  await cell(a).getByRole("progressbar", { name: "回听进度" }).waitFor();
  await p.waitForFunction(() => window.rendered.at(-1)?.length > 10);
  await play(b);
  await playing(b).waitFor();
  assert.equal(await live(), 1);
  await playing(b).waitFor({ state: "hidden" });
  verifyMarker(await p.evaluate(() => window.rendered.at(-1)), 880);
  await play(a);
  await playing(a).click();
  assert.equal(await live(), 0);

  // Prove an obsolete, delayed fetch cannot restart the previous clip.
  const held = gate();
  let intercepted = false;
  const route = `**/messages/${a.id}/audio`;
  await p.route(
    route,
    async (r) => {
      const response = await r.fetch();
      intercepted = true;
      await held.promise;
      await r.fulfill({ response });
    },
    { times: 1 },
  );
  try {
    await play(a);
    await wait(() => intercepted, "held clip");
    await cell(a).getByRole("button", { name: "取消加载" }).waitFor();
    await play(b);
    await playing(b).waitFor();
  } finally {
    held.release();
  }
  await playing(b).waitFor({ state: "hidden" });
  assert.equal(await live(), 0);
  assert.equal(await p.evaluate(() => window.rendered.at(-2).length), 0);
  verifyMarker(await p.evaluate(() => window.rendered.at(-1)), 880);
  await p.evaluate(() => {
    window.failPlayback = true;
  });
  await play(b);
  await visible(cell(b), "回听失败");
  await p.evaluate(() => {
    window.failPlayback = false;
  });
  await play(b);
  await playing(b).waitFor();
  await click(panel, "完整原文");
  assert.equal(await live(), 0);
  assert.equal(await panel.locator(".answer-audio").count(), 2);
  await click(panel, "逐题复盘");
  await play(a);
  await playing(a).waitFor();
  await click(p, "关闭历史详情");
  assert.equal(await live(), 0);
  await row(id).click();
  await cell(a).locator("select").selectOption("pending");
  await click(panel, "保存复盘");
  await visible(panel, "归属已保存");
  await panel.getByRole("button", { name: /^待确认/ }).click();
  await listen(a, 440);
  await click(panel, "逐题复盘");
  const file = path.join(dataDir, "audio", `${id}.pcm`);
  fs.truncateSync(file, b.audio.end_sample * 2 - 2);
  await play(b);
  await visible(cell(b), "超出了录音文件的范围");
  assert.ok(
    await cell(b).getByRole("button", { name: "回听原声" }).isDisabled(),
  );
  await panel.getByRole("button", { name: /^待确认/ }).click();
  await listen(a, 440);
  fs.unlinkSync(file);
  await p.reload();
  await visible(panel, "找不到本场录音文件");
  await visible(p.getByTestId("history-detail"), "总分：84.0");
  await click(panel, "完整原文");
  assert.equal(await panel.locator(".answer-audio button:disabled").count(), 2);
  assert.deepEqual(
    (await detail(id)).messages.map((m) => m.text),
    [question, answer, answer, extra],
  );
  // Simulate a pre-upgrade response using the public history shape.
  await p.route(`**/sessions/${id}`, async (route) => {
    const json = await (await route.fetch()).json();
    for (const m of json.messages) m.audio = undefined;
    json.review.answers[0].source = "unknown";
    await route.fulfill({ json });
  });
  await p.reload();
  await click(panel, "完整原文");
  await visible(panel, "旧记录未区分语音和文字");
  await visible(panel, "缺少可靠的录音位置");
  assert.equal(await panel.locator(".answer-audio button:disabled").count(), 1);
  await visible(p.getByTestId("history-detail"), "总分：84.0");
  console.log(
    "PASS",
    mode,
    "reconnect, reversed ASR, mixed rates, restart, switching, reassignment, unavailable files, 375px",
  );
};
