// Keep the same three sessions through a restart or an installed upgrade.
// All audio travels through the real browser/Core pipeline, with synthetic input.
const assert = require("node:assert/strict");
const {
  check,
  click,
  prepare,
  rerunOpening,
  visible,
  wait,
} = require("./browser-fixture.cjs");
const { gate } = require("./verify-m1.cjs");
const { meter, observe, verifyMarker } = require("./audio-meter.cjs");

module.exports = async function practiceMac({
  mode,
  previous,
  address,
  url,
  service,
  ctx,
  launch,
  stop,
  ready,
}) {
  const { state } = service;
  const read = async (endpoint) => {
    const response = await fetch(url + endpoint);
    assert.equal(response.status, 200, endpoint);
    if (endpoint.endsWith("/audio"))
      return Buffer.from(await response.arrayBuffer());
    return response.json();
  };
  const detail = (id) => read(`sessions/${id}`);
  const open = async () => {
    const page = await ctx.newPage();
    await page.goto(address);
    await visible(
      page.getByTestId("audio-format"),
      mode === "pcm" ? "PCM" : "Opus",
    );
    await visible(page, "双工通道已连接");
    return page;
  };
  const row = (page, id) =>
    page.locator(`button.history-item[title="会话 ${id}"]`);
  const reports = (page) => page.getByTestId("score-reports");
  const version = (page) => reports(page).getByLabel("评分报告版本");
  const owner = launch(previous);
  await ready(owner);
  const p = await open();
  await visible(p, "先设置对话生成");
  await p.locator("#model-provider").fill("openai-compatible");
  await prepare(p, `http://127.0.0.1:${service.server.address().port}/v1`);
  assert.equal((await read("config")).llm.provider, "openai-compatible");
  assert.deepEqual(await read("sessions"), []);
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["mic", "playback", "asr", "tts"]) await check(p, kind);

  const background = "项目背景是什么？";
  const followup = "技术选型时，为什么选 SQLite？";
  const other = "怎么验证恢复？";
  const first = "我做了离线题库。";
  const second = "题目保存在设备上。";
  const extra = "补充一点，需要断网练习。";
  const answer = "选 SQLite，方便本机查询。";
  const retakeAnswer = "本机查询不依赖网络，但需要处理同步。";
  const transcript = p.getByTestId("transcript");
  const send = async (text) => {
    await p.getByPlaceholder("输入消息…").fill(text);
    await click(p, "发送");
    await visible(transcript, text);
  };
  const speak = async (hz, text) => {
    state.recognition = gate();
    if (text) state.recognition.release(text);
    await p.evaluate((f) => window.markedAnswer(f), hz);
  };
  // Return only judgments linked to the material in this request.
  let count = 0;
  async function score(overall, expected, points) {
    count++;
    await wait(() => state.scores.length === count, `evaluation ${count}`);
    const request = state.scores.at(-1);
    const { session_id, questions } = request.index;
    assert.deepEqual(
      questions.map((q) => q.text),
      expected,
    );
    const evaluations = questions.map((q) => {
      const { message_id, turn } = q.answers[0];
      const quote =
        q.text === background
          ? "离线题库"
          : q.text === other
            ? "重启检查"
            : "本机查询";
      assert.ok(request.turns[turn - 1].includes(quote));
      return {
        session_id,
        question_id: q.question_id,
        name: "depth",
        status: "scored",
        score: q.text === followup ? points : 85,
        message_id,
        quote,
        reason: "说明了处理方式。",
        suggestion: "补充验证过程。",
      };
    });
    request.release({
      overall,
      dimensions: [{ name: "depth", score: overall }],
      evaluations,
    });
    await visible(reports(p), `总分：${overall}.0`);
    return session_id;
  }

  state.question = `<q>${background}</q>`;
  state.duration = 3;
  state.reply = (_, text) =>
    text === extra
      ? `<followup>${followup}</followup>`
      : text === first
        ? "收到。"
        : "好的。";
  await click(p, "开始会话");
  await visible(transcript, background);
  await p.waitForFunction(
    () =>
      window.liveSources.size > 0 &&
      window.tracks.some((t) => t.readyState === "live"),
  );
  const stops = await p.evaluate(() => window.stops);
  state.duration = 0.25;
  await speak(440, first);
  await visible(p.getByTestId("barge-in"), "已触发 1 次");
  await p.waitForFunction(
    (n) => window.stops > n && !window.liveSources.size,
    stops,
  );
  await visible(transcript, "收到。");
  await speak(880, second);
  await visible(transcript, "好的。");
  await send(extra);
  await visible(transcript, followup);
  await speak(440);
  await wait(() => state.asr.length === 3, "last recognition");
  await click(p, "结束会话");
  await visible(p, "收尾中");
  assert.equal(state.scores.length, 0);
  state.recognition.release(answer);
  const source = await score(90, [background, followup], 70);
  assert.deepEqual(state.scores[0].turns, [
    background,
    first,
    "收到。",
    second,
    "好的。",
    extra,
    followup,
    answer,
  ]);
  const original = await detail(source);
  const [q1, q2] = original.review.questions;
  assert.equal(q2.kind, "followup");
  const answers = original.review.answers;
  assert.deepEqual(
    answers.map((a) => [a.source, a.question_id]),
    [
      ["voice", q1.id],
      ["voice", q1.id],
      ["text", q1.id],
      ["voice", q2.id],
    ],
  );

  state.question = `<q>${other}</q>`;
  await click(p, "仅文字开始");
  await visible(transcript, other);
  await send("重启检查。");
  await visible(transcript, "好的。");
  await click(p, "结束会话");
  const secondSession = await score(83, [other]);
  assert.notEqual(secondSession, source);
  const untouched = await detail(secondSession);
  await row(p, source).click();
  await visible(reports(p), "总分：90.0");
  await rerunOpening(p);
  assert.equal(await score(92, [background, followup], 78), source);
  assert.deepEqual(state.scores[2].turns, state.scores[0].turns);
  assert.deepEqual((await detail(source)).reports[1], original.reports[0]);
  await version(p).selectOption("1");
  const evaluation = (page) =>
    reports(page).locator(`[data-evaluation="${q2.id}"]`);
  await click(evaluation(p), "重练此题");
  const dialog = p.getByRole("dialog");
  await visible(dialog, followup);
  await visible(dialog, "第 1 版");
  await click(dialog, "语音重练");
  await visible(p.getByTestId("opening"), "首题播报完成");
  await speak(880, retakeAnswer);
  await visible(transcript, retakeAnswer);
  await click(p, "结束会话");
  const child = await score(86, [followup], 82);
  assert.deepEqual(state.scores[3].turns, [followup, retakeAnswer]);
  const retake = await detail(child);
  assert.deepEqual(retake.retake, {
    session_id: source,
    question_id: q2.id,
    report_version: 1,
  });
  await click(p, "对照两次回答");
  await visible(dialog.getByTestId("comparison-delta"), "+12");
  await dialog.getByLabel("原场报告版本").selectOption("2");
  await visible(dialog.getByTestId("comparison-delta"), "+4");
  await click(dialog, "关闭对照");

  const snapshot = async () => {
    const audio = (id, mid) => read(`sessions/${id}/messages/${mid}/audio`);
    return {
      config: await read("config"),
      practices: await read("practice-configs"),
      history: await read("sessions"),
      original: await detail(source),
      second: await detail(secondSession),
      retake: await detail(child),
      pair: await read(`sessions/${child}/comparison/${source}`),
      wav: await Promise.all(
        [0, 1, 3].map((i) => audio(source, answers[i].message_id)),
      ),
      childWav: await audio(child, retake.review.answers[0].message_id),
    };
  };
  const expected = await snapshot();
  assert.deepEqual(
    expected.history.map((s) => s.session_id),
    [child, secondSession, source],
  );
  assert.deepEqual(
    expected.retake.reports.map((r) => r.overall),
    [86],
  );
  assert.deepEqual(
    expected.second.reports.map((r) => r.overall),
    [83],
  );
  assert.deepEqual(expected.second, untouched);
  assert.deepEqual(
    expected.original.reports.map((r) => r.overall),
    [92, 90],
  );
  assert.equal(expected.pair.dimensions[0].delta, 4);
  await p.close();
  async function replay() {
    const page = await open();
    await row(page, source).click();
    await visible(reports(page), "总分：92.0");
    await version(page).selectOption("1");
    await visible(reports(page), "总分：90.0");
    await evaluation(page)
      .getByRole("button", { name: /定位发言/ })
      .click();
    const review = page.getByTestId("review");
    const segment = (i) =>
      review.locator(`[data-answer="${answers[i].message_id}"]`);
    const mark = segment(3).locator("mark");
    await mark.waitFor();
    assert.equal(await mark.textContent(), "本机查询");
    assert.ok(await mark.evaluate((el) => el === document.activeElement));
    await page.evaluate(observe, `(${meter.toString()})()`);
    async function play(scope, hz) {
      await click(scope, "回听原声");
      const playing = scope.getByRole("button", { name: "停止回听" });
      await playing.waitFor();
      await playing.waitFor({ state: "hidden" });
      verifyMarker(await page.evaluate(() => window.rendered.at(-1)), hz);
    }
    await play(segment(0), 440);
    await play(segment(1), 880);
    await visible(segment(2), extra);
    assert.equal(await segment(2).locator(".answer-audio").count(), 0);
    await play(segment(3), 440);
    await row(page, child).click();
    await click(page, "对照两次回答");
    const pair = page.getByRole("dialog");
    await visible(pair.getByTestId("comparison-delta"), "+4");
    assert.equal(await pair.getByLabel("原场报告版本").inputValue(), "2");
    await play(pair.getByTestId("answers-retake"), 880);
    await page.close();
  }

  await replay();
  await stop(owner);
  const restarted = launch();
  await ready(restarted);
  assert.deepEqual(await snapshot(), expected);
  await replay();
  if (previous) {
    await stop(restarted);
    await ready(launch());
    assert.deepEqual(await snapshot(), expected);
  }
  assert.equal(state.openings.length, 2);
  assert.equal(state.scores.length, 4);
  assert.equal(state.asr.length, 4);
  console.log(
    "PASS",
    mode,
    previous ? "practice upgrade" : "practice restart",
    "barge-in, pending last turn, 3 sessions, 4 reports, +12 to +4, quote and 4 verified clips",
  );
};
