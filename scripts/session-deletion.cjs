// Complete M3 using the exact two-question review and offline archive from
// the export suite. Only the fixture's temporary data directory is touched.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

module.exports = async function verifyDeletion({
  p,
  mode,
  session,
  other,
  url,
  state,
  dataDir,
  click,
  check,
  visible,
  wait,
  row,
  detail,
  history,
  send,
  result,
  restart,
  preview,
  download,
  selected,
}) {
  const id = session.session_id;
  const otherBefore = await detail(other);
  const pcm = path.join(dataDir, "audio", `${id}.pcm`);
  const before = fs.readFileSync(pcm);
  const clips = session.messages.filter((m) => m.audio);
  const copy = selected.read(`audio/${clips[0].id}.wav`);
  const endpoint = (route) => new URL(route, url).href;
  const get = (route) => p.request.get(endpoint(route));
  const status = async (route, n) =>
    assert.equal((await get(route)).status(), n);
  const audioPath = (mid) => `/sessions/${id}/messages/${mid}/audio`;
  const oldTag = (await get(`/sessions/${id}/export`)).headers().etag;
  const dialog = p.locator("dialog.deletion-dialog[open]");
  const open = async (audio, expected = id) => {
    await click(p, audio ? "只删录音" : "删除整场");
    await visible(dialog, expected);
    await visible(dialog, "不会同步删除");
    await visible(dialog, audio ? "不能回听或重新分析" : "全部成绩");
    assert.ok(
      await dialog.evaluate(
        (el) =>
          el.scrollWidth <= el.clientWidth &&
          el.getBoundingClientRect().bottom <= innerHeight,
      ),
    );
  };
  const removals = [];
  p.on("request", (r) => {
    if (r.method() === "DELETE") removals.push(r.postDataJSON());
  });
  await open(true);
  await visible(dialog, "2 题 · 4 段发言 · 2 段语音转录");
  await click(dialog, "取消删除");
  await open(false);
  await p.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  assert.deepEqual(removals, []);
  assert.deepEqual(await detail(id), session);
  assert.ok(before.equals(fs.readFileSync(pcm)));

  const observer = await p.context().newPage();
  const exporter = await p.context().newPage();
  for (const page of [observer, exporter]) {
    await page.goto(url);
    await page.locator(`button.history-item[title="会话 ${id}"]`).click();
    await visible(page.getByTestId("history-detail"), id);
  }
  await click(exporter, "导出本场");
  await visible(exporter.getByRole("dialog"), "2 段原声");
  const start = async (page) => {
    const cell = page.locator(`[data-answer="${clips[0].id}"]`);
    await click(cell, "回听原声");
    await cell.getByRole("button", { name: "停止回听" }).waitFor();
    return page.evaluate(() => window.stops);
  };
  const first = await start(p);
  const second = await start(observer);
  await open(true);
  await click(dialog, "确认只删录音");
  await visible(p, "已删除本场录音。");
  for (const [page, prior] of [
    [p, first],
    [observer, second],
  ]) {
    await visible(page, "录音已删除，无法回听");
    await page.waitForFunction(() => window.liveSources.size === 0);
    assert.ok(
      await page.evaluate((n) => window.stops > n, prior),
      "scheduled clip was not stopped",
    );
    assert.equal(await page.locator(".answer-audio button:enabled").count(), 0);
  }
  await exporter.getByRole("dialog").waitFor({ state: "hidden" });
  await exporter.close();
  assert.equal(fs.existsSync(pcm), false);
  assert.deepEqual(removals, [{ session_id: id, scope: "audio" }]);
  for (const clip of clips) await status(audioPath(clip.id), 404);
  const stale = await p.request.post(endpoint(`/sessions/${id}/export`), {
    headers: { "If-Match": oldTag },
  });
  assert.equal(stale.status(), 412);
  await preview("录音已删除");
  const text = await download(id, "after-audio-deletion");
  assert.equal(text.manifest.clip_count, 0);
  assert.deepEqual(text.manifest.score, session.score);
  assert.deepEqual(fs.readdirSync(text.folder).sort(), [
    "index.html",
    "manifest.json",
  ]);
  assert.deepEqual(
    text.manifest.groups.flatMap((g) => g.answers.map((a) => a.text)),
    session.messages.filter((m) => m.role === "user").map((m) => m.text),
  );
  assert.deepEqual((await detail(id)).review, session.review);
  assert.deepEqual(await detail(other), otherBefore);
  await restart();
  await p.reload();
  await visible(p.getByTestId("history-detail"), id);
  await visible(p, "本场录音已删除");
  assert.equal(await p.locator(".answer-audio button:enabled").count(), 0);
  assert.equal((await detail(id)).recording_deleted, true);
  for (const clip of clips) await status(audioPath(clip.id), 404);

  // A directory at the exact file path makes unlinking fail even when the
  // test runs with elevated permissions. Do not recursively remove it.
  fs.mkdirSync(pcm);
  const sentinel = path.join(pcm, "keep");
  fs.writeFileSync(sentinel, "untouched");
  await open(false);
  await click(dialog, "确认删除整场");
  const pending = p.locator(".cleanup");
  await visible(pending, "清理未完成 · 删除整场");
  await visible(pending, id);
  assert.equal(fs.readFileSync(sentinel, "utf8"), "untouched");
  await row(id).waitFor({ state: "detached" });
  await observer
    .locator(`button.history-item[title="会话 ${id}"]`)
    .waitFor({ state: "detached" });
  await observer.getByTestId("history-detail").waitFor({ state: "detached" });
  await observer.close();
  const gone = async () => {
    await status(`/sessions/${id}`, 404);
    await status(`/sessions/${id}/export`, 404);
    await status(audioPath(clips[0].id), 404);
    assert.deepEqual(
      (await history()).map((item) => item.session_id),
      [other],
    );
    assert.deepEqual(await detail(other), otherBefore);
    assert.equal((await (await get("/score")).json()).session_id, other);
  };
  await gone();
  await restart();
  await p.reload();
  await visible(pending, id);
  await click(pending, "重试清理");
  await wait(() => removals.length === 3, "failed retry");
  await pending.getByRole("button", { disabled: false }).waitFor();
  fs.unlinkSync(sentinel);
  fs.rmdirSync(pcm);
  await click(pending, "重试清理");
  await pending.waitFor({ state: "detached" });
  assert.deepEqual(
    removals.slice(1),
    Array(3).fill({ session_id: id, scope: "session" }),
  );
  assert.ok(copy.equals(selected.read(`audio/${clips[0].id}.wav`)));
  await gone();
  console.log(
    "PASS",
    mode,
    "cancel, two playing tabs, stale preview, audio-only, saved ZIP, interrupted full deletion and restart retry, B unchanged",
  );

  // Delete the latest session while its score is still in flight. Neither
  // the live transcript/event log nor a new idle snapshot may bring it back.
  state.question = "<q>丙场的问题？</q>";
  state.reply = () => "丙场回应。";
  await check(p, "llm");
  await click(p, "开始会话");
  await visible(p.getByTestId("transcript"), "丙场的问题");
  await send("丙场回答。", "丙场回应。");
  await click(p, "结束会话");
  await wait(() => state.scores.length === 3, "held score");
  const latest = (await history())[0].session_id;
  await visible(p.getByTestId("current-score"), "评分中");
  await open(false, latest);
  await visible(dialog, "将取消本次评分");
  await click(dialog, "确认删除整场");
  await visible(p, "已删除整场练习");
  await row(latest).waitFor({ state: "detached" });
  state.scores[2].release(result(99));
  await status(`/sessions/${latest}`, 404);
  for (const name of ["transcript", "events", "score-panel"]) {
    assert.doesNotMatch(await p.getByTestId(name).textContent(), /丙场/);
  }
  await gone();
  await restart();
  await p.reload();
  await visible(p.getByTestId("current-score"), "总分：93.0");
  assert.doesNotMatch(await p.getByTestId("events").textContent(), /丙场/);
  await gone();
  assert.deepEqual(await (await get("/sessions/pending-cleanups")).json(), []);
  console.log(
    "PASS",
    mode,
    "deleted latest session during scoring, cleared transcript and events, no resurrection after restart",
  );
};
