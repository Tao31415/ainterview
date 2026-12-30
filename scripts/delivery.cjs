const fs = require("node:fs");
const path = require("node:path");
const assert = require("node:assert/strict");
const { check, click, wait, visible } = require("./browser-fixture.cjs");

module.exports = async function verifyDelivery({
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
  const spoken = ["断网也能用。", "重试三次。"];
  const extra = "文字补充不算语音。";
  // Two questions leave assignment pending, so the score request has
  // no session-specific question index. Compare the entire wire payload.
  state.question = "<q>如何离线？</q><q>如何重试？</q>";
  state.duration = 0.2;
  const panel = p.getByTestId("delivery");
  let reads = 0;
  p.on("request", (r) => {
    if (r.url().endsWith("/delivery")) reads++;
  });
  const report = p.getByTestId("score-reports");
  const read = async (id) => {
    const response = await p.request.get(
      new URL(`/sessions/${id}/delivery`, p.url()).href,
    );
    assert.equal(response.status(), 200);
    assert.equal(response.headers()["cache-control"], "no-store");
    return response.json();
  };
  const segment = (mid) => panel.locator(`[data-segment="${mid}"]`);
  const open = async () => {
    await panel.locator(":scope > summary").click();
    await visible(panel, "计算口径");
  };
  async function exercise(pause) {
    const beforeOpen = reads;
    await click(p, "开始会话");
    await visible(p.getByTestId("transcript"), "如何离线？");
    await p.evaluate(() => {
      window.allowed = true;
    });
    for (const k of ["mic", "playback", "asr", "tts"]) await check(p, k);
    await microphone(p);
    const pending = [];
    for (const [freq, gap] of [
      [440, pause],
      [880, 0.2],
    ]) {
      const before = state.asr.length;
      state.recognition = gate();
      pending.push(state.recognition);
      await p.evaluate(([f, s]) => window.markedAnswer(f, s), [freq, gap]);
      await wait(() => state.asr.length === before + 1, "delivery audio");
    }
    await click(p, "关闭麦克风");
    await p.getByPlaceholder("输入消息…").fill(extra);
    await click(p, "发送");
    const n = state.scores.length;
    await click(p, "结束会话");
    await visible(p, "还有 2 段语音等待识别");
    pending[1].release(spoken[1]);
    await visible(p, "还有 1 段语音等待识别");
    pending[0].release(spoken[0]);
    await wait(() => state.scores.length === n + 1, "content scoring");
    const score = state.scores[n];
    assert.deepEqual(score.turns, ["如何离线？如何重试？", ...spoken, extra]);
    score.release(result(86));
    const id = (await history())[0].session_id;
    await visible(row(id), "总分 86.0");
    await visible(report, "总分：86.0");
    assert.equal(reads, beforeOpen, "closed panel should not read recordings");
    await open();
    const before = await detail(id);
    const measured = await read(id);
    assert.equal(measured.session_id, id);
    assert.deepEqual(
      measured.segments.map((s) => s.message_id),
      before.messages.slice(1).map((m) => m.id),
    );
    assert.equal(measured.segments.length, 3);
    const [a, b, text] = measured.segments;
    assert.equal(text.status, "text");
    assert.equal(text.metrics, null);
    await visible(segment(text.message_id), "文字补充，不计入语音");
    const near = (value, target) =>
      assert.ok(
        Math.abs(value - target) <= 50,
        `${value} outside tolerance of ${target}`,
      );
    for (const [clip, gap, chars] of [
      [a, pause, 5],
      [b, 0.2, 4],
    ]) {
      const m = clip.metrics;
      assert.equal(m.characters, chars);
      assert.equal(m.pause_count, 1);
      near(m.pause_ms, 1000 * gap);
      near(m.duration_ms, 800 + 1000 * gap);
      const line = segment(clip.message_id);
      await visible(line, `${m.characters_per_minute.toFixed(1)} 字/分钟`);
      await visible(line, `1 次，共 ${m.pause_ms} 毫秒`);
    }
    const total = measured.total;
    assert.equal(total.characters, 9);
    assert.equal(total.pause_count, 2);
    assert.equal(total.pause_ms, a.metrics.pause_ms + b.metrics.pause_ms);
    await visible(panel, "计入 2 / 2 段语音转录");
    await visible(panel, `${total.characters_per_minute.toFixed(1)} 字/分钟`);
    await visible(panel, `2 次 · ${total.pause_ms} 毫秒`);
    await visible(panel, "不计入内容分");
    await panel.getByText("计算口径").click();
    await visible(panel, "150 毫秒");
    await visible(panel, "段间等待");
    assert.doesNotMatch(await report.innerText(), /字\/分钟|毫秒|表达分析/);
    assert.equal(before.reports.length, 1);
    assert.equal(before.reports[0].overall, 86);
    return { id, measured, request: score.request, reports: before.reports };
  }
  const A = await exercise(0.2);
  // Reset device readiness so both runs open in text mode before
  // explicitly enabling the same microphone after the question.
  await p.reload();
  await check(p, "llm");
  await visible(p, "可以开始文字练习");
  const B = await exercise(0.4);
  assert.notEqual(A.id, B.id);
  assert.deepEqual(A.request, B.request);
  assert.ok(
    B.measured.total.characters_per_minute <
      A.measured.total.characters_per_minute,
  );
  assert.ok(B.measured.total.pause_ms - A.measured.total.pause_ms > 100);
  assert.equal((await history()).length, 2);
  for (const target of [A, B]) {
    const entry = (await history()).find((s) => s.session_id === target.id);
    assert.equal(entry.overall, 86);
  }
  await p.setViewportSize({ width: 375, height: 812 });
  assert.ok(
    await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
  );
  await restart();
  await p.reload();
  await row(A.id).click();
  await visible(report, "总分：86.0");
  await open();
  assert.deepEqual(await read(A.id), A.measured);
  const [a, b] = A.measured.segments;
  const file = path.join(dataDir, "audio", `${A.id}.pcm`);
  const saved = fs.readFileSync(file);
  const corrupt = Buffer.from(saved);
  corrupt[(await detail(A.id)).messages[2].audio.start_sample * 2] ^= 1;
  fs.writeFileSync(file, corrupt);
  await click(panel, "重新测量");
  await visible(segment(b.message_id), "未通过校验");
  await visible(panel, "计入 1 / 2");
  assert.deepEqual((await read(A.id)).total, a.metrics);
  fs.writeFileSync(file, saved);
  await click(panel, "重新测量");
  await visible(panel, "计入 2 / 2");
  // Hold an actual pre-deletion response across the deletion notification.
  // It must not repopulate the view after the recording is gone.
  let held;
  const release = gate();
  let delivered = false;
  await p.route(
    `**/sessions/${A.id}/delivery`,
    async (route) => {
      const response = await route.fetch();
      held = await response.json();
      await release.promise;
      try {
        await route.fulfill({ response });
      } finally {
        delivered = true;
      }
    },
    { times: 1 },
  );
  try {
    await click(panel, "重新测量");
    await wait(() => held, "in-flight measurement");
    assert.deepEqual(held, A.measured);
    await click(p, "只删录音");
    await click(p.getByRole("dialog"), "确认只删录音");
    await visible(panel, "录音已删除，无法再测量");
  } finally {
    release.release();
  }
  await wait(() => delivered, "released measurement");
  assert.doesNotMatch(await panel.innerText(), /字\/分钟|重新测量/);
  const removed = await read(A.id);
  assert.equal(removed.total, null);
  assert.deepEqual(
    removed.segments.map((s) => s.status),
    ["deleted", "deleted", "text"],
  );
  assert.deepEqual((await detail(A.id)).reports, A.reports);
  await row(B.id).click();
  await open();
  assert.deepEqual(await read(B.id), B.measured);
  assert.deepEqual((await detail(B.id)).reports, B.reports);
  // A saved non-answer changes the coverage of the open panel without
  // rerunning content scoring or rewriting the original report.
  const review = p.getByTestId("review");
  const [first, second] = B.measured.segments;
  await review.getByRole("button", { name: /^待确认/ }).click();
  await review
    .getByLabel(`回答归属 ${first.message_id}`)
    .selectOption("ignored");
  await visible(panel, "计入 2 / 2");
  await click(review, "保存复盘");
  await visible(review, "归属已保存");
  await visible(segment(first.message_id), "已标为非回答");
  await visible(panel, "计入 1 / 2");
  assert.deepEqual((await read(B.id)).total, second.metrics);
  assert.deepEqual((await detail(B.id)).reports, B.reports);
  assert.equal(state.scores.length, 2);
  await p.route(
    `**/sessions/${B.id}/delivery`,
    (route) => route.fulfill({ status: 500 }),
    { times: 1 },
  );
  await click(panel, "重新测量");
  await visible(panel, "暂时无法核对");
  await visible(report, "总分：86.0");
  assert.equal(await panel.locator(".delivery-total").count(), 0);
  await click(panel, "重试分析");
  await visible(panel, "计入 1 / 2");
  await click(p, "关闭历史详情");
  await p.reload();
  await check(p, "llm");
  await visible(p, "可以开始文字练习");
  await click(p, "开始会话");
  await visible(p.getByTestId("transcript"), "如何重试？");
  await p.getByPlaceholder("输入消息…").fill(extra);
  await click(p, "发送");
  await visible(p.getByTestId("transcript"), `追问 ${extra}`);
  await click(p, "结束会话");
  await wait(() => state.scores.length === 3, "text only score");
  state.scores[2].release(result(79));
  await visible(report, "总分：79.0");
  await open();
  await visible(panel, "本场只有文字回答");
  assert.doesNotMatch(await panel.innerText(), /字\/分钟|0 毫秒/);
  assert.equal((await read((await history())[0].session_id)).total, null);
  await row(A.id).click();
  await panel.locator(":scope > summary").click();
  await visible(panel, "录音已删除，无法再测量");
  await visible(report, "总分：86.0");
  assert.equal(state.scores.length, 3);
  console.log(
    "PASS",
    mode,
    "same score request and 86 points, two pauses, partial coverage, restart, audio removal, text only, 375px",
    A.measured.total,
    B.measured.total,
  );
};
