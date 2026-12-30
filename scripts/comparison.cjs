// Two answers with identical quotes, distinct audio and unrelated session totals.
const assert = require("node:assert/strict");
const {
  click,
  visible,
  wait,
  check,
  rerunOpening,
  savePractice,
} = require("./browser-fixture.cjs");
const { meter, observe, verifyMarker } = require("./audio-meter.cjs");

module.exports = async function verifyComparison({
  p,
  mode,
  history,
  dataDir,
  state,
  detail,
  row,
  restart,
  gate,
  microphone,
  result,
  upgrade,
}) {
  const dialog = p.getByRole("dialog");
  const report = p.getByTestId("score-reports");
  const transcript = p.getByTestId("transcript");
  const followup = "技术选型时，为什么选 SQLite？";
  const quote = "断网也能查题";
  const first = `原回答，${quote}。`;
  const second = `重练回答，${quote}，但要处理同步。`;
  const extra = "还有离线写入的冲突。";
  state.question = "<q>项目背景是什么？</q>";
  state.reply = (_, text) =>
    text === "无关项目经历" ? `<followup>${followup}</followup>` : "谢谢。";
  state.duration = 0.2;
  async function speak(hz, text) {
    state.recognition = gate();
    state.recognition.release(text);
    await p.evaluate((h) => window.markedAnswer(h), hz);
    await visible(transcript, text);
  }
  async function send(text) {
    await p.getByPlaceholder("输入消息…").fill(text);
    await click(p, "发送");
    await visible(transcript, text);
  }
  let count = 0;
  async function score(overall, points, isChild = false) {
    count++;
    await wait(
      () => state.scores.length === count,
      `comparison score ${count}`,
    );
    const e = state.scores[count - 1];
    const { session_id, questions } = e.index;
    assert.equal(questions.length, isChild ? 1 : 2);
    const evaluations = questions.map((q) => {
      const related = q.text === followup;
      return {
        session_id,
        question_id: q.question_id,
        name: "depth",
        status: "scored",
        score: related ? points : 98,
        message_id: q.answers[0].message_id,
        quote: related ? quote : "项目经历",
        reason: "说明了使用场景。",
        suggestion: related
          ? isChild
            ? "补充同步成本。"
            : "说出选型代价。"
          : "无关建议。",
      };
    });
    e.release({ ...result(overall), evaluations });
    await visible(report, `总分：${overall}.0`);
    return session_id;
  }
  await click(p, "开始会话");
  await visible(transcript, "项目背景是什么？");
  await send("无关项目经历");
  await visible(transcript, followup);
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["mic", "playback", "asr", "tts"]) await check(p, kind);
  await microphone(p);
  await speak(440, first);
  await click(p, "结束会话");
  const source = await score(90, 70);
  await click(report.locator("[data-evaluation]").last(), "重练此题");
  await click(dialog, "语音重练");
  await visible(p.getByTestId("opening"), "首题播报完成");
  await speak(880, second);
  await send(extra);
  await click(p, "结束会话");
  const child = await score(86, 82, true);
  const initial = await detail(child);
  const open = async () => {
    await click(p, "对照两次回答");
    await visible(dialog, followup);
  };
  const close = () => click(dialog, "关闭对照");
  const delta = dialog.getByTestId("comparison-delta");
  const sourceSelect = dialog.getByLabel("原场报告版本");
  const retakeSelect = dialog.getByLabel("重练报告版本");
  await open();
  await visible(delta, "+12");
  for (const text of [
    "70 分",
    "82 分",
    "说出选型代价",
    "补充同步成本",
    first,
    second,
    extra,
    "original criteria",
    "权重 0",
  ])
    await visible(dialog, text);
  assert.doesNotMatch(await dialog.innerText(), /无关|项目背景|90 分|86 分/);
  await p.evaluate(observe, `(${meter.toString()})()`);
  const play = async (side, hz) => {
    const answers = dialog.getByTestId(`answers-${side}`);
    await click(answers, "回听原声");
    const stop = answers.getByRole("button", { name: "停止回听" });
    await stop.waitFor();
    await stop.waitFor({ state: "hidden" });
    verifyMarker(await p.evaluate(() => window.rendered.at(-1)), hz);
  };
  for (const [side, hz] of [
    ["source", 440],
    ["retake", 880],
  ]) {
    await dialog
      .getByTestId(`grade-${side}`)
      .getByRole("button", { name: /定位发言/ })
      .click();
    const mark = dialog.getByTestId(`answers-${side}`).locator("mark");
    await mark.waitFor();
    assert.equal(await mark.textContent(), quote);
    assert.ok(await mark.evaluate((el) => el === document.activeElement));
    await play(side, hz);
  }
  await click(dialog.getByTestId("answers-source"), "回听原声");
  await dialog
    .getByTestId("answers-source")
    .getByRole("button", { name: "停止回听" })
    .waitFor();
  await play("retake", 880);
  await close();
  await row(source).click();
  await visible(report, "总分：90.0");
  await rerunOpening(p);
  assert.equal(await score(92, 78), source);
  await row(child).click();
  await open();
  await visible(delta, "+12");
  assert.equal(await sourceSelect.inputValue(), "1");
  await sourceSelect.selectOption("2");
  await visible(delta, "+4");
  await close();
  await restart();
  await p.reload();
  await open();
  await visible(delta, "+4");
  assert.equal(await sourceSelect.inputValue(), "2");
  assert.equal(await retakeSelect.inputValue(), "1");
  assert.equal((await detail(child)).retake.report_version, 1);
  assert.deepEqual(await detail(child), initial);
  await close();
  if (upgrade) return upgrade({ source, child, score, speak });
  if (process.argv.includes("--retake-deletion")) {
    return require("./retake-deletion.cjs")({
      p,
      mode,
      history,
      detail,
      row,
      restart,
      dataDir,
      gate,
      source,
      child,
      speak,
      score,
    });
  }
  const practice = p.getByTestId("practice-config");
  await practice.getByPlaceholder("评分标准").fill("新的取舍要求");
  await savePractice(p, "PUT");
  await click(p, "重跑评分");
  await dialog.getByLabel("本次评分标准").selectOption("default");
  await click(dialog, "确认重跑");
  assert.equal(await score(95, 91, true), child);
  await open();
  await visible(delta, "+4");
  await retakeSelect.selectOption("2");
  await visible(dialog, "标准不同");
  assert.equal(await delta.count(), 0);
  for (const text of [first, second, "新的取舍要求", "原场", "重练"])
    await visible(dialog, text);
  await p.setViewportSize({ width: 375, height: 812 });
  assert.ok(
    await dialog.evaluate((d) =>
      [d, d.querySelector(".export-body"), document.documentElement].every(
        (n) => n.scrollWidth <= n.clientWidth,
      ),
    ),
  );
  await retakeSelect.selectOption("1");
  await visible(delta, "+4");
  const saved = await detail(source);
  const childReports = (await detail(child)).reports;
  // Simulate deletion on a second page while the dialog remains open.
  const remove = (id, scope) =>
    p.request.delete(new URL(`/sessions/${id}/deletion`, p.url()).href, {
      data: { session_id: id, scope },
    });
  await p.evaluate(observe, `(${meter.toString()})()`);
  const right = dialog.getByTestId("answers-retake");
  await click(right, "回听原声");
  const playing = right.getByRole("button", { name: "停止回听" });
  await playing.waitFor();
  assert.equal((await remove(source, "audio")).status(), 200);
  await playing.waitFor({ state: "hidden" });
  verifyMarker(await p.evaluate(() => window.rendered.at(-1)), 880);
  await visible(delta, "+4");
  await visible(dialog.getByTestId("answers-source"), "录音已删除");
  await visible(dialog.getByTestId("answers-retake"), second);
  await visible(dialog, first);
  await play("retake", 880);
  assert.deepEqual((await detail(source)).reports, saved.reports);
  assert.deepEqual((await detail(child)).reports, childReports);
  await click(right, "回听原声");
  await playing.waitFor();
  assert.equal((await remove(child, "audio")).status(), 200);
  await visible(right, "录音已删除");
  await playing.waitFor({ state: "detached" });
  await visible(delta, "+4");
  assert.deepEqual((await detail(child)).reports, childReports);
  assert.equal((await remove(source, "session")).status(), 200);
  await dialog.waitFor({ state: "detached" });
  await p.getByTestId("retake-origin").waitFor({ state: "detached" });
  assert.equal(
    await p.getByRole("button", { name: "对照两次回答" }).count(),
    0,
  );
  assert.equal((await detail(child)).retake, undefined);
  assert.equal(state.scores.length, 4);
  console.log(
    "PASS",
    mode,
    "comparison: 70→82 +12, explicit 78→82 +4 after restart, criteria mismatch, both quotes and 440/880 Hz, audio deletion, unlink, 375px",
  );
};
