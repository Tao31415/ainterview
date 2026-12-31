// Exercise public history, selection, edit conflicts and restoration against a
// real Core. Each codec uses its own database and simulated devices.
const assert = require("node:assert/strict");
module.exports = async function verifyReview({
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
}) {
  const first = "请介绍项目背景。";
  const second = "为什么选择本地存储？";
  const spoken = ["最初是单机应用。", "后来支持了同步。"];
  const extra = "补充一点，必须离线。";
  const last = "离线可用。";
  const transcript = p.getByTestId("transcript");
  const panel = p.getByTestId("review");
  const tab = (target, name) =>
    target
      .getByRole("button", { name: new RegExp(`^${name}`) })
      .first()
      .click();
  const send = async (text, reply, { partial = false } = {}) => {
    await p.getByPlaceholder("输入消息…").fill(text);
    await click(p, "发送");
    await visible(transcript, reply);
    if (partial) return;
    const id = await p
      .getByTestId("active-practice")
      .getAttribute("data-session");
    await wait(async () => {
      const turn = (await detail(id)).messages.at(-1);
      return turn?.role === "assistant" && turn.text === reply;
    }, "committed interviewer turn");
  };
  const end = async (index) => {
    await click(p, "结束会话");
    await wait(() => state.scores.length === index, "score");
    state.scores[index - 1].release(result(81));
    await visible(p.getByTestId("current-score"), "总分：81.0");
    await panel.waitFor();
    return (await history())[0].session_id;
  };
  const save = async (target = panel) => {
    await click(target, "保存复盘");
    await visible(target, "归属已保存");
  };
  const reopenLatest = async (id) => {
    await restart();
    await p.reload();
    // Rendering the latest review moves the history list below it. Wait
    // for that layout before clicking. Both views show the same questions.
    const latest = p.getByTestId("current-score");
    await visible(latest, `最近结束 ${id}`);
    await latest.getByTestId("review").waitFor();
    const item = row(id);
    await item.click();
    const selected = p.getByTestId("history-detail");
    await visible(selected, `历史会话 ${id}`);
    await selected.getByTestId("review").waitFor();
    assert.equal(await item.getAttribute("aria-pressed"), "true");
  };
  state.question = `<q>${first}</q>`;
  state.duration = 0.25;
  const replies = new Map([
    [spoken[0], "收到。"],
    [spoken[1], "好的。"],
    [extra, `<followup>${second}</followup>`],
    [last, "谢谢。"],
  ]);
  state.reply = (_, text) => replies.get(text);
  await click(p, "开始会话");
  await visible(transcript, first);
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const k of ["mic", "playback", "asr", "tts"]) await check(p, k);
  await microphone(p);
  for (const [i, text] of spoken.entries()) {
    state.recognition = gate();
    state.recognition.release(text);
    if (exporting) {
      await p.evaluate((hz) => window.markedAnswer(hz), 440 * (i + 1));
    } else {
      await p.evaluate(() => window.speak());
      await visible(p.getByTestId("barge-in"), `已触发 ${i + 1} 次`);
      await p.evaluate(() => window.quiet());
    }
    await wait(() => state.speech.includes(replies.get(text)), "spoken answer");
  }
  await click(p, "关闭麦克风");
  if (!exporting) {
    await p.reload();
    await visible(p, "进行中 · 控制页");
    await visible(transcript, spoken[1]);
    await check(p, "llm");
  }
  await send(extra, second);
  await send(last, "谢谢。");
  assert.ok(!(await transcript.innerText()).includes("<"));
  const audioURL = (session, mid) =>
    new URL(`/sessions/${session}/messages/${mid}/audio`, url).href;
  const activeID = await p
    .getByTestId("active-practice")
    .getAttribute("data-session");
  const active = await detail(activeID);
  assert.ok(active.messages.every((m) => m.audio === undefined));
  assert.equal(
    (await p.request.get(audioURL(activeID, active.messages[1].id))).status(),
    404,
  );
  const id = await end(1);
  const before = await detail(id);
  assert.deepEqual(
    before.review.questions.map((q) => q.text),
    [first, second],
  );
  const voiceID = before.review.answers[0].message_id;
  const wav = await p.request.get(audioURL(id, voiceID));
  assert.equal(wav.status(), 200);
  assert.equal(wav.headers()["content-type"], "audio/wav");
  assert.equal(wav.headers()["cache-control"], "no-store");
  assert.equal(
    (await p.request.get(audioURL(id, before.messages[0].id))).status(),
    404,
  );
  const [q1, q2] = before.review.questions;
  assert.deepEqual(
    before.messages
      .filter((m) => m.audio?.status === "ready")
      .map((m) => m.text),
    spoken,
  );
  assert.equal(q2.kind, "followup");
  assert.deepEqual(
    before.review.answers.map((a) => a.source),
    ["voice", "voice", "text", "text"],
  );
  assert.deepEqual(
    before.review.answers.map((a) => a.question_id),
    [q1.id, q1.id, q1.id, q2.id],
  );
  assert.deepEqual(state.scores[0].turns, [
    first,
    spoken[0],
    "收到。",
    spoken[1],
    "好的。",
    extra,
    second,
    last,
    "谢谢。",
  ]);
  assert.deepEqual(state.speech, ["收到。", "好的。"]);
  const cards = panel.locator("[data-question]");
  assert.equal(await cards.count(), 2);
  assert.equal(await cards.first().locator("[data-answer]").count(), 3);
  await p.setViewportSize({ width: 375, height: 812 });
  assert.ok(
    await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
  );
  await p.setViewportSize({ width: 1200, height: 900 });
  const other = await p.context().newPage();
  await other.goto(url);
  const remote = other.getByTestId("review");
  await remote.getByRole("heading", { name: second, exact: true }).waitFor();
  await remote.locator("select").first().selectOption(q2.id);
  await cards.last().locator("select").selectOption("pending");
  await save();
  await visible(remote, "另一页面已更新");
  assert.ok(
    (await remote.locator(".review-save").innerText()).includes(spoken[0]),
  );
  await click(remote, "取消修改");
  await other.close();
  await tab(panel, "待确认");
  await visible(panel, last);
  await visible(panel, `上文 · ${second}`);
  await panel.locator("select").first().selectOption(q2.id);
  await save();
  await tab(panel, "逐题复盘");
  await click(cards.first(), "取消此题");
  await save();
  await tab(panel, "待确认");
  assert.equal(await panel.locator("[data-answer]").count(), 3);
  await panel.locator("summary").filter({ hasText: "已取消" }).click();
  await click(panel, "恢复");
  await save();
  assert.equal(
    (await detail(id)).review.answers.filter((a) => a.state === "pending")
      .length,
    3,
  );
  for (let i = 0; i < 3; i++) {
    await panel.locator("select").first().selectOption(q1.id);
    await save();
  }
  await reopenLatest(id);
  await panel.getByRole("heading", { name: second, exact: true }).waitFor();
  const restored = await detail(id);
  assert.deepEqual(restored.messages, before.messages);
  assert.deepEqual(restored.score, before.score);
  assert.deepEqual(restored.review.answers, before.review.answers);
  assert.equal(state.scores.length, 1);
  await click(p, "关闭历史详情");
  console.log(
    "PASS",
    mode,
    "mixed input, original order, two pages, cancellation, restore, restart",
  );
  if (exporting) {
    await require("./session-export.cjs")({
      p,
      mode,
      state,
      url,
      dataDir,
      detail,
      history,
      click,
      visible,
      check,
      wait,
      row,
      result,
      send,
      gate,
      restart,
      session: restored,
    });
    return;
  }
  await check(p, "llm");
  await click(p, "开始会话");
  await visible(transcript, first);
  const one = "为什么要离线？";
  const two = "如何同步？";
  const partial = "能举一个例子吗？";
  state.reply = () => `<q>${one}</q><followup>${two}</followup>`;
  await send(last, one + two);
  state.holdReply = { ...gate(), text: `<followup>${partial}</followup>` };
  state.reply = () => state.holdReply.text;
  await send(last, partial, { partial: true });
  state.reply = () => "收到。";
  await send("补充材料", "收到。");
  state.holdReply.release();
  const secondID = await end(2);
  const b = await detail(secondID);
  assert.equal(
    (await p.request.get(audioURL(secondID, voiceID))).status(),
    404,
  );
  assert.deepEqual(
    await (await p.request.get(audioURL(id, voiceID))).body(),
    await wav.body(),
  );
  assert.deepEqual(
    b.review.questions.map((q) => q.text),
    [first, one, two, partial],
  );
  assert.deepEqual(
    b.review.answers.map((a) => a.state),
    ["assigned", "pending", "pending"],
  );
  assert.deepEqual(
    b.review.fragments.map((f) => f.text),
    [partial],
  );
  assert.ok(!state.scores[1].turns.includes(partial));
  assert.ok(!b.messages.some((m) => m.text === partial));
  await tab(panel, "待确认");
  await panel.getByRole("heading", { name: partial, exact: true }).waitFor();
  const openSelection = async (text) => {
    await click(panel, "从原文选题");
    const field = panel.getByLabel("选取题面").filter({ visible: true });
    await field.waitFor();
    assert.deepEqual(
      await field.evaluate((el) => [
        el === document.activeElement,
        el.value.slice(el.selectionStart, el.selectionEnd),
      ]),
      [true, text],
    );
    return field;
  };
  await openSelection(partial);
  await tab(panel, "待确认");
  await click(panel, "确认为追问");
  await save();
  await panel.locator("select").first().selectOption(b.review.questions[2].id);
  await save();
  await panel.locator("select").first().selectOption(b.review.questions[3].id);
  await save();
  const done = await detail(secondID);
  assert.deepEqual(
    done.review.answers.map((a) => a.question_id),
    [0, 2, 3].map((i) => done.review.questions[i].id),
  );
  await tab(panel, "完整原文");
  await visible(panel, "中断片段");
  const original = panel.locator(".history-messages li").last();
  await original.locator("summary").click();
  await click(original, "标为面试题");
  await save();
  assert.equal((await detail(secondID)).review.questions.length, 5);
  await reopenLatest(secondID);
  await panel.getByRole("heading", { name: partial, exact: true }).waitFor();
  assert.deepEqual(
    (await detail(secondID)).review.answers,
    done.review.answers,
  );
  assert.deepEqual((await detail(id)).review, restored.review);
  console.log(
    "PASS",
    mode,
    "multi-question, repeated text, interrupted display, manual selection, isolation",
  );

  // An interviewer can put two distinct prompts inside one marker. The
  // next answer needs confirmation, even if the page reconnects in between.
  await click(p, "关闭历史详情");
  await check(p, "llm");
  await click(p, "开始会话");
  await visible(transcript, first);
  const lead = "🙂 你提到「离线同步」。\r\n";
  const prompt = "🙂 为什么离线？\r\n如何同步?";
  const reply = "断网时先写本地。";
  state.reply = () => `${lead}<followup>${prompt}</followup>`;
  await send(last, lead + prompt);
  await p.reload();
  await visible(p, "进行中 · 控制页");
  await visible(transcript, prompt);
  await check(p, "llm");
  state.reply = () => "谢谢。";
  await send(reply, "谢谢。");
  const thirdID = await end(3);
  const pending = await detail(thirdID);
  assert.deepEqual(
    pending.review.questions.map((q) => [q.text, q.state]),
    [
      [first, "active"],
      [prompt, "pending"],
    ],
  );
  assert.deepEqual(
    pending.review.answers.map((a) => a.state),
    ["assigned", "pending"],
  );
  assert.deepEqual(
    state.scores[2].index.questions.map((q) => q.text),
    [first],
  );
  await tab(panel, "待确认");
  const ambiguous = panel.locator("[data-answer]");
  await visible(ambiguous, "文字补充 · 待确认");
  await visible(ambiguous, `上文 · ${lead}${prompt}`);
  await visible(ambiguous, "下文 · 谢谢。");
  await click(panel, "忽略片段");
  await save();
  const dismissed = panel.locator("summary").filter({ hasText: "已取消" });
  await dismissed.click();
  await click(panel, "恢复");
  await save();
  assert.deepEqual(
    (await detail(thirdID)).review.questions,
    pending.review.questions,
  );
  const field = await openSelection("🙂 为什么离线？\n如何同步?");
  const originalPrompt = panel
    .locator(".history-messages li")
    .filter({ hasText: prompt });
  const selectRange = async (text) => {
    await field.focus();
    await field.evaluate((el, text) => {
      const start = el.value.indexOf(text);
      if (start < 0) throw Error("question missing from original");
      el.setSelectionRange(start, start + text.length);
    }, text);
    await click(originalPrompt, "标为追问");
  };
  const selectQuestion = async (text) => {
    await selectRange(text);
    assert.equal(
      await panel.locator(".review-save p").first().textContent(),
      `标为追问 · ${text}`,
    );
    await save();
  };
  // Select in reverse order. The textarea normalizes CRLF to LF, while
  // the history must still point at the original Unicode code points.
  await selectRange("\n");
  await visible(originalPrompt, "题面不能只有空白");
  assert.equal(await panel.locator(".review-save").count(), 0);
  await selectQuestion("如何同步?");
  await selectQuestion("为什么离线？");
  const split = await detail(thirdID);
  const activeQuestions = split.review.questions.filter(
    (q) => q.state === "active",
  );
  assert.deepEqual(
    activeQuestions.map((q) => q.text),
    [first, "为什么离线？", "如何同步?"],
  );
  assert.deepEqual(split.review.answers, pending.review.answers);
  // Restoring the old compound candidate would put the already split
  // questions back in the pending list with no valid way to confirm them.
  await tab(panel, "待确认");
  await dismissed.click();
  await click(panel, "恢复");
  const [restore] = await Promise.all([
    p.waitForResponse(
      (r) =>
        r.request().method() === "PUT" &&
        r.url().endsWith(`/sessions/${thirdID}/review`),
    ),
    click(panel, "保存复盘"),
  ]);
  assert.equal(restore.status(), 400);
  await visible(panel, "请先取消与这段原文重叠的题目");
  await click(panel, "取消修改");
  assert.deepEqual((await detail(thirdID)).review, split.review);
  await ambiguous.locator("select").selectOption(activeQuestions[2].id);
  await save();
  const assigned = await detail(thirdID);
  assert.deepEqual(assigned.review.answers, [
    pending.review.answers[0],
    {
      ...pending.review.answers[1],
      state: "assigned",
      question_id: activeQuestions[2].id,
    },
  ]);
  assert.deepEqual(assigned.messages, pending.messages);
  assert.deepEqual(assigned.reports, pending.reports);
  await reopenLatest(thirdID);
  await cards
    .nth(2)
    .getByRole("heading", { name: "如何同步?", exact: true })
    .waitFor();
  assert.deepEqual(await cards.locator("[data-answer] > p").allTextContents(), [
    last,
    reply,
  ]);
  await visible(cards.nth(1), "暂无已归属的回答");
  await visible(cards.nth(2).locator("[data-answer]"), reply);
  assert.deepEqual((await detail(thirdID)).review, assigned.review);
  assert.equal(state.scores.length, 3);
  console.log(
    "PASS",
    mode,
    "ambiguous follow-up, live reconnect, Unicode selection, assignment after restart",
  );
};
