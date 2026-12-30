// Start from the two-question review after manual correction and restart.
// All downloads and file changes stay inside the per-codec scratch directory.
const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const { pathToFileURL } = require("node:url");

module.exports = async function verifyExport({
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
  session,
}) {
  const id = session.session_id;
  const secondQuestion = "乙场独有的问题？";
  const secondAnswer = "乙场独有的文字。";
  state.question = `<q>${secondQuestion}</q>`;
  state.reply = () => "收到乙场回答。";
  await check(p, "llm");
  await click(p, "开始会话");
  await visible(p.getByTestId("transcript"), secondQuestion);
  await send(secondAnswer, "收到乙场回答。");
  await click(p, "结束会话");
  await wait(() => state.scores.length === 2, "second score");
  const other = (await history())[0].session_id;
  assert.notEqual(other, id);
  const dialog = p.getByRole("dialog", { name: "核对导出内容" });
  const preview = async (expected) => {
    await click(p, "导出本场");
    await visible(dialog, expected);
  };
  let downloads = 0;
  p.on("download", () => downloads++);
  async function download(sid, label) {
    const [file] = await Promise.all([
      p.waitForEvent("download"),
      click(dialog, "确认下载 ZIP"),
    ]);
    assert.equal(file.suggestedFilename(), `ainterview-${sid}.zip`);
    const folder = path.join(dataDir, label);
    const archive = `${folder}.zip`;
    await file.saveAs(archive);
    execFileSync("unzip", ["-qq", archive, "-d", folder]);
    const read = (entry) => fs.readFileSync(path.join(folder, entry));
    const index = read("index.html").toString();
    const raw = read("manifest.json").toString();
    const manifest = JSON.parse(raw);
    assert.equal(manifest.session_id, sid);
    assert.ok(index.includes(sid));
    for (const marker of [
      "original interviewer",
      "original question",
      "endpoint",
      "api_key",
      "practice_config",
      "127.0.0.1",
      sid === id ? secondAnswer : id,
      sid === id ? secondQuestion : "最初是单机应用。",
      sid === id ? other : id,
    ]) {
      assert.ok(
        !(index + raw).includes(marker),
        "unrelated material in download",
      );
    }
    const current = await detail(sid);
    assert.deepEqual(manifest.reports, current.reports);
    if (manifest.reports.length) {
      assert.ok(index.includes("original criteria"));
      assert.equal(manifest.reports[0].model, "original");
    } else {
      assert.ok(!(index + raw).includes("original criteria"));
    }
    return { folder, manifest, read, index };
  }

  // A score arriving between preview and submission must not silently change the ZIP.
  await preview(other);
  await visible(dialog, "暂无可用评分");
  await visible(dialog, "本场没有可导出的原声");
  const textOnly = await download(other, "text-only");
  assert.equal(textOnly.manifest.score, null);
  assert.equal(textOnly.manifest.clip_count, 0);
  assert.ok(textOnly.index.includes(secondAnswer));
  assert.deepEqual(fs.readdirSync(textOnly.folder).sort(), [
    "index.html",
    "manifest.json",
  ]);
  await preview(other);
  state.scores[1].release(result(93));
  await wait(
    async () => (await detail(other)).score?.overall === 93,
    "score saved",
  );
  await click(dialog, "确认下载 ZIP");
  await visible(dialog, "已变化");
  assert.equal(downloads, 1);
  await click(dialog, "重新核对");
  await visible(dialog, "总分 93");
  await click(dialog, "取消导出");

  await row(id).click();
  await visible(p.getByTestId("history-detail"), id);
  await p.setViewportSize({ width: 375, height: 812 });
  const checkNarrow = async () => {
    await preview(id);
    await visible(dialog, "2 题 · 4 段发言 · 2 段原声");
    await visible(dialog, "总分 81");
    await visible(dialog, "第 2 题 · 追问");
    assert.equal(await dialog.locator(".export-range").count(), 2);
    assert.ok(
      await dialog.evaluate(
        (el) =>
          el.scrollWidth <= el.clientWidth &&
          el.getBoundingClientRect().bottom <= innerHeight &&
          el.querySelector(".export-body").scrollWidth <=
            el.querySelector(".export-body").clientWidth,
      ),
    );
    for (const m of session.messages.filter((m) => m.role === "user")) {
      await visible(dialog, m.text);
      if (m.audio)
        await visible(
          dialog,
          `采样点 [${m.audio.start_sample}, ${m.audio.end_sample})`,
        );
    }
  };
  if (process.argv.includes("--deletion")) {
    const { meter, observe, verifyMarker } = require("./audio-meter.cjs");
    await p.evaluate(observe, `(${meter.toString()})()`);
    const measured = [];
    for (const [i, m] of session.messages.filter((m) => m.audio).entries()) {
      const cell = p.locator(`[data-answer="${m.id}"]`);
      await click(cell, "回听原声");
      const playing = cell.getByRole("button", { name: "停止回听" });
      await playing.waitFor();
      await playing.waitFor({ state: "hidden" });
      measured.push(
        verifyMarker(
          await p.evaluate(() => window.rendered.at(-1)),
          440 * (i + 1),
        ),
      );
    }
    console.log(
      "PASS",
      mode,
      "M3 playback after review edits and restart",
      measured,
    );
  }
  await checkNarrow();
  await p.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  assert.equal(downloads, 1);
  await checkNarrow();
  const selected = await download(id, "selected");
  const { manifest } = selected;
  assert.deepEqual(manifest.score, session.score);
  assert.deepEqual(
    manifest.groups.map((g) => g.text),
    session.review.questions.map((q) => q.text),
  );
  assert.deepEqual(
    manifest.groups.map((g) => g.answers.length),
    [3, 1],
  );
  const answers = manifest.groups.flatMap((g) => g.answers);
  assert.deepEqual(
    answers.map((a) => a.text),
    session.messages.filter((m) => m.role === "user").map((m) => m.text),
  );
  const clips = answers.filter((a) => a.file);
  assert.equal(clips.length, 2);
  assert.deepEqual(
    fs.readdirSync(path.join(selected.folder, "audio")).sort(),
    clips.map((c) => path.basename(c.file)).sort(),
  );
  for (const a of answers) {
    const m = session.messages.find((m) => m.id === a.message_id);
    assert.equal(a.text, m.text);
    if (!m.audio) {
      assert.equal(a.file, undefined);
      assert.equal(a.range, undefined);
      continue;
    }
    const { status, ...range } = m.audio;
    assert.equal(status, "ready");
    assert.deepEqual(a.range, range);
    const wav = await p.request.get(
      new URL(`/sessions/${id}/messages/${m.id}/audio`, url).href,
    );
    assert.ok(selected.read(a.file).equals(await wav.body()), "WAV mismatch");
  }
  // A fresh browser context cannot reach Core or reuse the session page.
  const isolated = await p
    .context()
    .browser()
    .newContext({ offline: true, viewport: { width: 375, height: 812 } });
  try {
    const offline = await isolated.newPage();
    const network = [];
    offline.on("request", (r) => {
      if (!r.url().startsWith("file:")) network.push(r.resourceType());
    });
    await offline.goto(
      pathToFileURL(path.join(selected.folder, "index.html")).href,
    );
    await visible(offline, "总分 81");
    assert.deepEqual(
      await offline.locator('article[id^="answer-"] p').allTextContents(),
      answers.map((a) => a.text),
    );
    assert.equal(await offline.locator("audio").count(), 2);
    assert.ok(
      await offline.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    );
    for (const [i, clip] of clips.entries()) {
      const audio = offline.locator("audio").nth(i);
      assert.equal(await audio.getAttribute("src"), clip.file);
      const elapsed = await audio.evaluate(async (el) => {
        await el.play();
        await new Promise((resolve, reject) => {
          el.onended = resolve;
          el.onerror = reject;
          setTimeout(() => reject(Error("offline playback timeout")), 5000);
        });
        return el.currentTime;
      });
      assert.ok(
        elapsed > 0.9 && elapsed < 1.15,
        `offline clip duration ${elapsed}`,
      );
    }
    assert.deepEqual(network, []);
  } finally {
    await isolated.close();
  }

  // Even a completed response cannot initiate a download after cancellation.
  const hold = gate();
  let buffered = false;
  const pattern = `**/sessions/${id}/export`;
  await checkNarrow();
  await p.route(
    pattern,
    async (route) => {
      const response = await route.fetch();
      buffered = true;
      await hold.promise;
      await route.fulfill({ response });
    },
    { times: 1 },
  );
  try {
    await click(dialog, "确认下载 ZIP");
    await wait(() => buffered, "held archive");
    await click(dialog, "取消导出");
  } finally {
    hold.release();
  }
  await checkNarrow();
  if (process.argv.includes("--deletion")) {
    await click(dialog, "取消导出");
    assert.equal(downloads, 2);
    await require("./session-deletion.cjs")({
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
    });
    return;
  }
  fs.unlinkSync(path.join(dataDir, "audio", `${id}.pcm`));
  await click(dialog, "确认下载 ZIP");
  await visible(dialog, "已变化");
  await click(dialog, "重新核对");
  await visible(dialog, "找不到录音文件");
  await visible(dialog, "2 题 · 4 段发言 · 0 段原声");
  const missing = await download(id, "without-audio");
  assert.deepEqual(missing.manifest.score, session.score);
  assert.deepEqual(fs.readdirSync(missing.folder).sort(), [
    "index.html",
    "manifest.json",
  ]);
  assert.deepEqual(
    missing.manifest.groups.flatMap((g) => g.answers.map((a) => a.text)),
    answers.map((a) => a.text),
  );
  assert.equal(downloads, 3);
  assert.equal((await detail(other)).score.overall, 93);
  console.log(
    "PASS",
    mode,
    "A/B export, two exact WAVs played offline, pending score, cancelled response, missing audio, 375px",
  );
};
