// Exercise the visible report selection and real Core in both audio modes.
const assert = require("node:assert/strict");
const {
  check,
  click,
  visible,
  wait,
  savePractice,
} = require("./browser-fixture.cjs");

module.exports = async function verifyRetake({
  p,
  mode,
  state,
  history,
  detail,
  row,
  restart,
  gate,
  result,
}) {
  const report = p.getByTestId("score-reports");
  const transcript = p.getByTestId("transcript");
  const selected = "技术选型时，为什么选 SQLite？";
  const background = "项目背景是什么？";
  const first = "原项目介绍";
  const old = "原场答案";
  const answer = "断网仍能查询。";
  const send = async (text) => {
    await p.getByPlaceholder("输入消息…").fill(text);
    await click(p, "发送");
    await visible(transcript, text);
  };
  const score = async (index, n) => {
    await wait(() => state.scores.length === index, "scoring request");
    const e = state.scores[index - 1];
    e.release(result(n));
    await visible(report, `总分：${n}.0`);
    return e;
  };
  state.question = `<q>${background}</q>`;
  state.reply = (_system, text) =>
    text === first ? `<followup>${selected}</followup>` : "谢谢。";
  await click(p, "开始会话");
  await visible(transcript, background);
  await send(first);
  await visible(transcript, selected);
  await send(old);
  await visible(transcript, "谢谢。");
  await click(p, "结束会话");
  const orig = await score(1, 90);
  assert.equal(orig.index.questions.length, 2);
  const source = orig.index.session_id;
  const qid = orig.index.questions[1].question_id;
  const practice = p.getByTestId("practice-config");
  await practice.getByPlaceholder("评分标准").fill("新版标准");
  await practice.locator('input[type="number"]').fill("0.7");
  await practice.getByLabel("题目库").fill("修改后的题库");
  await savePractice(p, "PUT");
  await click(p, "重跑评分");
  await visible(p.getByRole("dialog"), "新版标准");
  await click(p, "确认重跑");
  await score(2, 78);
  const unchanged = await detail(source);
  await row(source).click();
  await report.getByLabel("评分报告版本").selectOption("1");
  const q = report.locator(`[data-evaluation="${qid}"]`);
  await visible(q, selected);
  const dialog = p.getByRole("dialog");
  await click(q, "重练此题");
  await visible(dialog, "第 1 版");
  await visible(dialog, selected);
  await visible(dialog, "original criteria");
  assert.doesNotMatch(
    await dialog.innerText(),
    /项目背景|原场答案|新版标准|修改后的题库/,
  );
  await click(dialog, "取消重练");
  assert.equal((await history()).length, 1);
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["mic", "playback", "asr", "tts"]) await check(p, kind);
  state.duration = 0.25;
  await p.setViewportSize({ width: 375, height: 812 });
  await click(q, "重练此题");
  await visible(dialog, "权重 0");
  assert.ok(
    await dialog.evaluate((d) =>
      [d, d.querySelector(".export-body")].every(
        (el) => el.scrollWidth <= el.clientWidth,
      ),
    ),
  );
  await click(dialog, "语音重练");
  const active = p.getByTestId("active-practice");
  await visible(active, "同题重练");
  await visible(p.getByTestId("retake-origin"), "第 1 版");
  await visible(transcript, selected);
  await visible(p.getByTestId("opening"), "首题播报完成");
  const child = await active.getAttribute("data-session");
  assert.notEqual(child, source);
  await p.waitForFunction(() =>
    window.tracks.some((t) => t.readyState === "live"),
  );
  assert.deepEqual(state.speech, [selected]);
  assert.deepEqual(await transcript.locator(".turn-text").allInnerTexts(), [
    selected,
  ]);
  assert.equal(state.openings.length, 1);
  await click(p, "开始会话");
  await row(source).click();
  await click(q, "重练此题");
  await visible(dialog, "请等待当前会话结束并完成收尾");
  assert.ok(
    await dialog.getByRole("button", { name: "文字重练" }).isDisabled(),
  );
  await click(dialog, "取消重练");
  await click(p, "关闭历史详情");
  await p.reload();
  await visible(active, "同题重练");
  await visible(transcript, selected);
  await restart();
  await visible(p.getByTestId("retake-origin"), "第 1 版");
  assert.equal(await active.getAttribute("data-session"), child);
  assert.deepEqual(state.speech, [selected]);
  assert.equal(state.openings.length, 1);
  assert.deepEqual(await transcript.locator(".turn-text").allInnerTexts(), [
    selected,
  ]);
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["llm", "mic", "playback", "asr", "tts"])
    await check(p, kind);
  await click(p, "开启麦克风");
  await p.waitForFunction(() =>
    window.tracks.some((t) => t.readyState === "live"),
  );
  state.recognition = gate();
  await p.evaluate(() => window.markedAnswer(440));
  await wait(() => state.asr.length === 1, "retake voice");
  state.recognition.release(answer);
  await visible(transcript, answer);
  await send("再补充一句。");
  await click(p, "结束会话");
  const after = await score(3, 82);
  assert.equal(after.index.session_id, child);
  assert.equal(after.index.questions.length, 1);
  assert.equal(after.index.questions[0].text, selected);
  assert.notEqual(after.index.questions[0].question_id, qid);
  assert.deepEqual(after.turns, [selected, answer, "再补充一句。"]);
  assert.match(after.system, /depth \(weight 0\): original criteria/);
  assert.doesNotMatch(
    JSON.stringify(after.request),
    /原场答案|原项目介绍|项目背景|新版标准|修改后的题库/,
  );
  assert.equal(state.replies.length, 2);
  assert.deepEqual(state.speech, [selected]);
  await restart();
  await p.reload();
  await visible(report, "总分：82.0");
  const d = await detail(child);
  assert.deepEqual(d.retake, {
    session_id: source,
    question_id: qid,
    report_version: 1,
  });
  assert.equal(d.messages[1].audio.status, "ready");
  assert.equal(d.reports[0].dimensions[0].criteria, "original criteria");
  assert.equal(d.review.questions.length, 1);
  assert.equal(d.review.answers.length, 2);
  assert.ok(
    d.review.answers.every((a) => a.question_id === d.review.questions[0].id),
  );
  assert.deepEqual(await detail(source), unchanged);
  assert.equal((await history()).length, 2);
  await visible(p.getByTestId("current-score"), "来源会话");
  await row(source).click();
  await visible(report, "新版标准");
  const other = report.locator("[data-evaluation]").first();
  await click(other, "重练此题");
  await visible(dialog, "第 2 版");
  await visible(dialog, "新版标准");
  await visible(dialog, "请先完成对话生成检查");
  await click(dialog, "取消重练");
  await check(p, "llm");
  await click(other, "重练此题");
  await click(dialog, "文字重练");
  await visible(transcript, background);
  await send("文字重练答案");
  await click(p, "结束会话");
  const second = await score(4, 88);
  assert.deepEqual(second.turns, [background, "文字重练答案"]);
  assert.match(second.system, /depth \(weight 0.7\): 新版标准/);
  assert.equal(
    (await detail(second.index.session_id)).retake.report_version,
    2,
  );
  assert.deepEqual(await detail(child), d);
  assert.deepEqual(await detail(source), unchanged);
  assert.equal(state.openings.length, 1);
  assert.deepEqual(state.speech, [selected]);
  assert.ok(
    await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
  );
  // A synthesis failure never regenerates the question or creates a new session.
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["mic", "playback", "asr", "tts"]) await check(p, kind);
  await row(source).click();
  await report.getByLabel("评分报告版本").selectOption("1");
  await click(q, "重练此题");
  state.rejectSpeech = true;
  await click(dialog, "语音重练");
  await visible(p.getByTestId("opening"), "语音合成失败");
  const interrupted = await active.getAttribute("data-session");
  state.rejectSpeech = false;
  await click(p, "重试播报");
  await visible(p.getByTestId("opening"), "首题播报完成");
  assert.equal(await active.getAttribute("data-session"), interrupted);
  assert.deepEqual(state.speech, [selected, selected, selected]);
  assert.deepEqual(
    (await detail(interrupted)).messages.map((m) => m.text),
    [selected],
  );
  await click(p, "结束会话");
  await visible(row(interrupted), "无需评分");
  assert.equal(state.scores.length, 4);
  assert.equal(state.openings.length, 1);
  await row(source).click();
  await click(p, "删除整场");
  await click(dialog, "确认删除整场");
  await row(child).click();
  await visible(report, "总分：82.0");
  await p.getByTestId("retake-origin").waitFor({ state: "detached" });
  const { retake: _removed, ...independent } = d;
  assert.deepEqual(await detail(child), independent);
  assert.equal((await history()).length, 3);
  console.log(
    "PASS",
    mode,
    "retake: v1 follow-up, original rubric, one playback, active restart, voice + text, independent 82, v2 text 88, TTS retry, source deletion, 375px",
  );
};
