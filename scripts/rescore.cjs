// Confirm one historical session across page changes and model failures.
// The local evaluator receives only synthetic material from this fixture.
const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const path = require("node:path");
const {
  check,
  click,
  visible,
  wait,
  savePractice,
} = require("./browser-fixture.cjs");

module.exports = async function verifyRescore({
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
}) {
  const report = p.getByTestId("score-reports");
  const panel = p.getByTestId("history-detail");
  const review = p.getByTestId("review");
  const dialog = p.getByRole("dialog");
  const delivery = p.getByTestId("delivery");
  const versions = report.getByLabel("评分报告版本");
  const practice = p.getByTestId("practice-config");
  const text = "断网也能查询本机题库。";
  const other = "B 只谈接口设计";
  const revision = "说明离线目标和取舍";
  const atScore = async (n) => {
    await wait(() => state.scores.length === n, `evaluation ${n}`);
    return state.scores[n - 1];
  };
  state.duration = 0.2;
  state.question = "<q>为什么选本机存储？</q><q>如何同步？</q>";
  await click(p, "开始会话");
  await visible(p.getByTestId("transcript"), "为什么选本机存储？");
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["mic", "playback", "asr", "tts"]) await check(p, kind);
  await microphone(p);
  state.recognition = gate();
  await p.evaluate(() => window.markedAnswer(440));
  await wait(() => state.asr.length === 1, "voice input");
  await click(p, "结束会话");
  await visible(p, "还有 1 段语音等待识别");
  state.recognition.release(text);
  const first = await atScore(1);
  assert.equal(first.index, undefined);
  first.release(result(78));
  await visible(report, "总分：78.0");
  await visible(report, "归属待确认");
  const a = (await history())[0].session_id;
  const old = await detail(a);
  const [q, second] = old.review.questions;
  const mid = old.review.answers[0].message_id;
  assert.equal(old.review.answers[0].state, "pending");
  // Reset device readiness and use text for B.
  await p.reload();
  await check(p, "llm");
  await visible(p, "可以开始文字练习");
  state.question = "B 的首题";
  await click(p, "开始会话");
  await visible(p.getByTestId("transcript"), state.question);
  await answer(p, other);
  await click(p, "结束会话");
  const forB = await atScore(2);
  assert.equal(forB.index.questions.length, 1);
  const [asked] = forB.index.questions;
  forB.release({
    ...result(83),
    evaluations: [
      {
        session_id: forB.index.session_id,
        question_id: asked.question_id,
        name: "depth",
        status: "scored",
        score: 83,
        quote: "接口设计",
        message_id: asked.answers[0].message_id,
        reason: "明确关注接口。",
        suggestion: "补充参数约束。",
      },
    ],
  });
  await visible(report, "总分：83.0");
  const b = (await history())[0].session_id;
  assert.notEqual(a, b);
  const untouched = await detail(b);
  const update = async (criteria) => {
    await practice.getByPlaceholder("评分标准").fill(criteria);
    await practice.locator('input[type="number"]').fill("0.75");
    return savePractice(p, "PUT");
  };
  const saved = await update(revision);
  await row(a).click();
  await visible(panel, a);
  await click(p, "重跑评分");
  await visible(dialog, "1 段发言待确认");
  await click(dialog, "取消重跑");
  await review.getByRole("button", { name: /^待确认/ }).click();
  await review.getByLabel(`回答归属 ${mid}`).selectOption(q.id);
  assert.equal(
    await review.getByRole("button", { name: "重跑评分" }).count(),
    0,
  );
  await click(review, "保存复盘");
  await visible(review, "归属已保存");
  await p.setViewportSize({ width: 375, height: 812 });
  const open = async () => {
    await click(p, "重跑评分");
    await visible(dialog, `会话 ${a}`);
    await visible(dialog, "评分模型 original");
    return dialog.getByLabel("本次评分标准");
  };
  // Another tab changes the standard while the user is reading. Recheck
  // at submission and ensure that rejecting it never calls the evaluator.
  await open();
  await visible(dialog, revision);
  const change = await p.request.put(
    new URL(`/practice-configs/${saved.id}`, p.url()).href,
    {
      data: {
        ...saved,
        rubric: [{ ...saved.rubric[0], criteria: "另一个页面保存的标准" }],
      },
    },
  );
  assert.ok(change.ok());
  await click(dialog, "确认重跑");
  await visible(panel, "评分条件、回答归属或评分状态已变化");
  assert.equal(state.scores.length, 2);
  assert.deepEqual((await detail(a)).reports, old.reports);
  await update(revision);
  const selection = await open();
  assert.equal(await selection.inputValue(), saved.id);
  await visible(dialog, revision);
  await visible(dialog, "depth · 权重 0.75");
  await selection.selectOption("opening");
  await visible(dialog, "original criteria");
  await selection.selectOption(saved.id);
  await visible(dialog, revision);
  await dialog.locator("summary").click();
  await visible(dialog, text);
  assert.doesNotMatch(
    await dialog.innerText(),
    /B 只谈|待确认|original criteria/,
  );
  assert.ok(
    await dialog.evaluate((d) =>
      [d, d.querySelector(".export-body")].every(
        (el) => el.scrollWidth <= el.clientWidth,
      ),
    ),
  );
  assert.equal(state.scores.length, 2);
  await click(dialog, "确认重跑");
  const run = await atScore(3);
  assert.deepEqual(run.turns, first.turns);
  assert.match(run.system, /depth \(weight 0\.75\): 说明离线目标和取舍/);
  assert.equal(run.index.session_id, a);
  assert.deepEqual(run.index.questions, [
    {
      question_id: q.id,
      text: q.text,
      answers: [{ message_id: mid, turn: 2 }],
    },
  ]);
  const valid = (score) => ({
    ...result(score),
    evaluations: [
      {
        session_id: a,
        question_id: q.id,
        name: "depth",
        status: "scored",
        message_id: mid,
        quote: "查询本机题库",
        score: 87,
        reason: "说明了断网时的查询范围。",
        suggestion: "补充同步冲突的例子。",
      },
    ],
  });
  await visible(row(a), "评分中");
  await row(b).click();
  await visible(panel, b);
  await p.reload();
  await visible(p, "双工通道已连接");
  await visible(panel, b);
  run.release(valid(92));
  await visible(row(a), "总分 92.0");
  await visible(report, "总分：83.0");
  assert.deepEqual(await detail(b), untouched);
  await row(a).click();
  await visible(report, "补充同步冲突的例子。");
  await visible(report, revision);
  const success = await detail(a);
  assert.deepEqual(success.practice_config, old.practice_config);
  assert.deepEqual(success.reports.slice(1), old.reports);
  assert.equal(success.reports[0].feedback.pending_count, 0);
  assert.equal(success.reports[0].dimensions[0].weight, 0.75);
  await versions.selectOption("1");
  await visible(report, "归属待确认");
  await visible(report, "original criteria");
  await versions.selectOption("2");
  await delivery.locator(":scope > summary").click();
  await visible(delivery, "计入 1 / 1 段语音转录");
  await visible(delivery, "1 次 ·");
  const locate = async () => {
    await report
      .getByRole("button", { name: new RegExp(`定位发言 ${mid}`) })
      .click();
    const target = review.locator(
      `[data-question="${q.id}"] [data-answer="${mid}"]`,
    );
    assert.equal(await target.locator("mark").textContent(), "查询本机题库");
    return target;
  };
  const voice = await locate();
  await click(voice, "回听原声");
  const playing = voice.getByRole("button", { name: "停止回听" });
  await playing.waitFor();
  await playing.waitFor({ state: "hidden" });
  // Each rejection must keep the last success and all earlier reports.
  for (const invalid of [
    { question_id: second.id },
    { score: 101 },
    { quote: "没有说过的引文" },
  ]) {
    await open();
    const count = state.scores.length;
    await click(dialog, "确认重跑");
    const attempt = await atScore(count + 1);
    assert.deepEqual(attempt.request, run.request);
    await visible(row(a), "评分中");
    const response = valid(99);
    Object.assign(response.evaluations[0], invalid);
    attempt.release(response);
    await visible(panel.getByTestId("score-error"), "评分结果无效");
    await visible(row(a), "上次有效总分 92.0");
    await wait(
      async () => (await detail(a)).score_status === "failed",
      "rejected report",
    );
    assert.deepEqual((await detail(a)).reports, success.reports);
  }
  await update("第三套标准");
  await restart();
  await p.reload();
  await visible(panel, a);
  await click(p, "重试评分");
  const retry = await atScore(7);
  assert.deepEqual(retry.request, run.request);
  retry.release(valid(93));
  await visible(report, "总分：93.0");
  await visible(report, revision);
  await click(p, "只删录音");
  await click(dialog, "确认只删录音");
  await visible(p, "已删除本场录音。");
  await delivery.locator(":scope > summary").click();
  await visible(delivery, "录音已删除，无法再测量");
  await open();
  await visible(dialog, "第三套标准");
  await click(dialog, "确认重跑");
  const last = await atScore(8);
  assert.match(last.system, /第三套标准/);
  assert.deepEqual(last.turns, run.turns);
  last.release(valid(96));
  await visible(report, "总分：96.0");
  await visible(report, "第三套标准");
  await visible(await locate(), "录音已删除，无法回听。");
  assert.equal(
    await delivery.getByRole("button", { name: "重新测量" }).count(),
    0,
  );
  const final = await detail(a);
  assert.deepEqual(
    final.reports.map((r) => [r.version, r.overall]),
    [
      [4, 96],
      [3, 93],
      [2, 92],
      [1, 78],
    ],
  );
  assert.deepEqual(final.reports.slice(2), success.reports);
  assert.deepEqual(final.practice_config, old.practice_config);
  assert.deepEqual(await detail(b), untouched);
  assert.equal(state.scores.length, 8);
  await click(p, "导出本场");
  await visible(dialog, "全部评分报告 · 共 4 版");
  const [download] = await Promise.all([
    p.waitForEvent("download"),
    click(dialog, "确认下载 ZIP"),
  ]);
  const zip = path.join(dataDir, "rescore.zip");
  await download.saveAs(zip);
  const raw = execFileSync("unzip", ["-p", zip, "manifest.json"], {
    encoding: "utf8",
  });
  assert.deepEqual(JSON.parse(raw).reports, final.reports);
  assert.doesNotMatch(raw, /B 只谈|没有说过的引文|endpoint|api_key|\.wav/);
  assert.doesNotMatch(
    execFileSync("unzip", ["-Z1", zip], { encoding: "utf8" }),
    /\.wav/,
  );
  assert.ok(
    await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
  );
  console.log(
    "PASS",
    mode,
    "M4: A 78/92/93/96, B 83 unchanged, review, selection, evidence, playback, 3 rejected evaluations, restart/retry, audio deletion, ZIP, 375px",
  );
};
