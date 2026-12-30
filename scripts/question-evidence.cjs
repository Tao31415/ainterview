// Exercise one voice and one text answer with the very same quotation.
// The evaluator is held until the assigned message IDs are independently
// checked against history. All data lives in the per-codec fixture directory.
const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const { pathToFileURL } = require("node:url");
const {
  check,
  click,
  wait,
  visible,
  rerunOpening,
} = require("./browser-fixture.cjs");
const { meter, observe, verifyMarker } = require("./audio-meter.cjs");

module.exports = async function verifyEvidence({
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
}) {
  const report = p.getByTestId("score-reports");
  const review = p.getByTestId("review");
  const transcript = p.getByTestId("transcript");
  const select = report.getByLabel("评分报告版本");
  const quote = "断网也能用。";
  const spoken = `我选本地存储。${quote}`;
  const typed = `🙂${quote}仍能查题。`;
  const pending = "再补充一条，恢复后同步。";
  const first = "为什么用本机数据库？";
  const second = "如何保证离线可用？";
  state.duration = 0.2;
  state.question = `<q>${first}</q>`;
  state.reply = (_, text) =>
    new Map([
      [spoken, `<followup>${second}</followup>`],
      [typed, "<q>如何同步？</q><q>冲突怎么办？</q>"],
      [pending, "<q>怎样压测？</q>"],
    ]).get(text);
  await click(p, "开始会话");
  await visible(transcript, first);
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const k of ["mic", "playback", "asr", "tts"]) await check(p, k);
  await microphone(p);
  state.recognition = gate();
  state.recognition.release(spoken);
  await p.evaluate(() => window.markedAnswer(440));
  await wait(() => state.speech.includes(second), "spoken follow-up");
  await click(p, "关闭麦克风");
  for (const [text, reply] of [
    [typed, "冲突怎么办？"],
    [pending, "怎样压测？"],
  ]) {
    await p.getByPlaceholder("输入消息…").fill(text);
    await click(p, "发送");
    await visible(transcript, reply);
  }
  await click(p, "结束会话");
  await wait(() => state.scores.length === 1, "automatic evaluation");
  const id = (await history())[0].session_id;
  const initial = await detail(id);
  const [q1, q2, q3] = initial.review.questions;
  const [a, b, c] = initial.review.answers.map((a) => a.message_id);
  const firstRequest = state.scores[0];
  assert.equal(firstRequest.index.session_id, id);
  assert.deepEqual(firstRequest.index.questions, [
    { question_id: q1.id, text: first, answers: [{ message_id: a, turn: 2 }] },
    { question_id: q2.id, text: second, answers: [{ message_id: b, turn: 4 }] },
  ]);
  assert.deepEqual(firstRequest.turns, [
    first,
    spoken,
    second,
    typed,
    "如何同步？冲突怎么办？",
    pending,
    "怎样压测？",
  ]);
  const scored = (question, mid, score, reason, suggestion) => ({
    session_id: id,
    question_id: question.id,
    name: "depth",
    status: "scored",
    message_id: mid,
    quote,
    score,
    reason,
    suggestion,
  });
  const feedback = [
    scored(q2, b, 74, "说明了离线行为。", "补充一次查题的例子。"),
    scored(q1, a, 0, "没有列出失败条件。", "说明磁盘写满时的处理。"),
  ];
  firstRequest.release({ ...result(81), evaluations: feedback });
  for (const text of [
    "总分：81.0",
    "0 分",
    "74 分",
    "说明磁盘写满时的处理。",
    "归属待确认",
    "未回答，不计分。",
  ])
    await visible(report, text);
  const v1 = (await detail(id)).reports[0];
  assert.deepEqual(
    v1.feedback.questions.map((q) => q.state),
    ["answered", "answered", "pending_answer", "pending_answer", "unanswered"],
  );
  assert.deepEqual(v1.answer_message_ids, [a, b, c]);
  assert.equal(v1.feedback.pending_count, 1);
  await p.setViewportSize({ width: 375, height: 812 });
  const fits = (page) =>
    page.evaluate(() => document.documentElement.scrollWidth <= innerWidth);
  assert.ok(await fits(p));
  const card = (q) => report.locator(`[data-evaluation="${q.id}"]`);
  async function locate(q, mid, changed = false) {
    await card(q)
      .getByRole("button", { name: new RegExp(`定位发言 ${mid}\\b`) })
      .click();
    const target = review.locator(
      changed
        ? `#original-${mid}`
        : `[data-question="${q.id}"] [data-answer="${mid}"]`,
    );
    const mark = target.locator("mark");
    await mark.waitFor();
    assert.equal(await mark.textContent(), quote);
    assert.equal(await review.locator("mark").count(), 1);
    assert.ok(
      await mark.evaluate((el) => {
        const box = el.getBoundingClientRect();
        return (
          el === document.activeElement &&
          box.top >= 0 &&
          box.bottom <= innerHeight
        );
      }),
    );
    return target;
  }
  await p.evaluate(observe, `(${meter.toString()})()`);
  await click(review, "完整原文");
  const voice = await locate(q1, a);
  await click(voice, "回听原声");
  const playing = voice.getByRole("button", { name: "停止回听" });
  await playing.waitFor();
  await playing.waitFor({ state: "hidden" });
  const measured = verifyMarker(
    await p.evaluate(() => window.rendered.at(-1)),
    440,
  );
  const text = await locate(q2, b);
  assert.equal(await text.locator(".answer-audio").count(), 0);
  await review.getByRole("button", { name: /^待确认/ }).click();
  await review.getByLabel(`回答归属 ${c}`).selectOption(q3.id);
  await click(review, "保存复盘");
  await visible(review, "归属已保存");
  assert.deepEqual((await detail(id)).reports, [v1]);
  await rerunOpening(p);
  await wait(() => state.scores.length === 2, "after confirmation");
  const rerun = state.scores[1];
  assert.deepEqual(rerun.turns, firstRequest.turns);
  assert.deepEqual(
    rerun.index.questions.map((q) => q.answers[0].message_id),
    [a, b, c],
  );
  const skipped = (question, status, reason) => ({
    session_id: id,
    question_id: question.id,
    name: "depth",
    status,
    reason,
  });
  rerun.release({
    ...result(92),
    evaluations: [
      scored(q2, b, 87, "有具体场景。", "量化响应时间。"),
      skipped(q1, "insufficient_evidence", "没有说明故障边界。"),
      skipped(q3, "not_applicable", "本题只核对术语。"),
    ],
  });
  for (const s of ["总分：92.0", "证据不足", "不适用", "量化响应时间。"])
    await visible(report, s);
  assert.doesNotMatch(await card(q1).innerText(), /0 分|定位发言/);
  const saved = (await detail(id)).reports;
  assert.deepEqual(saved[1], v1);
  await select.selectOption("1");
  await visible(report, "说明磁盘写满时的处理。");
  await locate(q1, a);
  await select.selectOption("2");
  await review.locator("mark").waitFor({ state: "detached" });
  await select.selectOption("1");
  await rerunOpening(p);
  await wait(() => state.scores.length === 3, "fabricated quotation");
  state.scores[2].release({
    ...result(99),
    evaluations: [
      { ...feedback[0], quote: "虚构引文。" },
      feedback[1],
      skipped(q3, "not_applicable", "本题只核对术语。"),
    ],
  });
  await visible(row(id), "评分失败");
  await visible(row(id), "总分 92.0");
  assert.equal(await select.inputValue(), "1");
  assert.deepEqual((await detail(id)).reports, saved);
  await review.getByLabel(`回答归属 ${a}`).selectOption(q2.id);
  await click(review, "保存复盘");
  await visible(review, "归属已保存");
  await visible(await locate(q1, a, true), "归属已变更");
  await restart();
  await p.reload();
  await visible(report, "证据不足");
  await select.selectOption("1");
  await visible(await locate(q1, a, true), "语音转录");
  const dialog = p.getByRole("dialog");
  await click(p, "只删录音");
  await click(dialog, "确认只删录音");
  await visible(p, "已删除本场录音。");
  await visible(await locate(q1, a, true), "录音已删除，无法回听。");
  await locate(q2, b);
  assert.deepEqual((await detail(id)).reports, saved);
  await click(p, "导出本场");
  await visible(dialog, "量化响应时间。");
  await visible(dialog, "说明磁盘写满时的处理。");
  const [file] = await Promise.all([
    p.waitForEvent("download"),
    click(dialog, "确认下载 ZIP"),
  ]);
  const folder = path.join(dataDir, "evidence");
  await file.saveAs(`${folder}.zip`);
  execFileSync("unzip", ["-qq", `${folder}.zip`, "-d", folder]);
  const manifest = JSON.parse(
    fs.readFileSync(path.join(folder, "manifest.json"), "utf8"),
  );
  assert.deepEqual(manifest.reports, saved);
  const ctx = await p
    .context()
    .browser()
    .newContext({ offline: true, viewport: { width: 375, height: 812 } });
  try {
    const page = await ctx.newPage();
    await page.goto(pathToFileURL(path.join(folder, "index.html")).href);
    const old = page.getByRole("region", { name: "第 1 版评分报告" });
    for (const [mid, content] of [
      [a, spoken],
      [b, typed],
    ]) {
      await old.locator(`.feedback a[href="#answer-${mid}"]`).click();
      await visible(page.locator(":target"), content);
    }
    assert.ok(await fits(page));
    assert.equal(await page.locator("audio").count(), 0);
  } finally {
    await ctx.close();
  }
  // Same prompt and quotation in a completely text-only second session.
  // Switching back to A must not leave B's marker, report or audio controls.
  assert.equal(state.scores.length, 3);
  state.reply = () => "明白了。";
  await check(p, "llm");
  // Reload cleared voice readiness. The primary action now starts text mode.
  await visible(p, "可以开始文字练习");
  const tracks = await p.evaluate(() => window.tracks.length);
  await click(p, "开始会话");
  await visible(transcript, first);
  await p.getByPlaceholder("输入消息…").fill(typed);
  await click(p, "发送");
  await visible(transcript, "明白了。");
  await click(p, "结束会话");
  await wait(() => state.scores.length === 4, "text-only evaluation");
  const other = (await history())[0].session_id;
  assert.notEqual(other, id);
  const otherReview = (await detail(other)).review;
  const otherQ = otherReview.questions[0];
  const mid = otherReview.answers[0].message_id;
  assert.equal(otherReview.answers[0].source, "text");
  assert.equal(await p.evaluate(() => window.tracks.length), tracks);
  const entry = state.scores[3];
  assert.deepEqual(entry.turns, [first, typed, "明白了。"]);
  assert.equal(entry.index.session_id, other);
  assert.notEqual(otherQ.id, q1.id);
  entry.release({
    ...result(96),
    evaluations: [
      {
        ...scored(otherQ, mid, 95, "本场是文字回答。", "再描述一次离线查题。"),
        session_id: other,
      },
    ],
  });
  await visible(row(other), "总分 96.0");
  await row(other).click();
  await visible(report, "本场是文字回答。");
  assert.equal(
    await (await locate(otherQ, mid)).locator(".answer-audio").count(),
    0,
  );
  await row(id).click();
  await visible(report, "量化响应时间。");
  assert.equal(await review.locator("mark").count(), 0);
  await locate(q2, b);
  assert.deepEqual((await detail(id)).reports, saved);
  assert.equal(state.scores.length, 4);
  console.log(
    "PASS",
    mode,
    "same quote, voice/text, separate text-only session, pending, skipped, versions, rejection, reassignment, restart, audio deletion, offline ZIP, 375px",
    measured,
  );
};
