// Continue the two-report comparison with a second retake of the same follow-up.
// Keep real HTTP responses and delay just one delivery across a deletion.
const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const { pathToFileURL } = require("node:url");
const {
  button,
  check,
  click,
  visible,
  wait,
} = require("./browser-fixture.cjs");
const { meter, observe, verifyMarker } = require("./audio-meter.cjs");

async function download(p, dataDir, saved, wav, excluded) {
  const id = saved.session_id;
  const dialog = p.getByRole("dialog", { name: "核对导出内容" });
  await click(p, "导出本场");
  await visible(dialog, "1 题 · 2 段发言 · 1 段原声");
  const [file] = await Promise.all([
    p.waitForEvent("download"),
    click(dialog, "确认下载 ZIP"),
  ]);
  assert.equal(file.suggestedFilename(), `ainterview-${id}.zip`);
  const dir = path.join(dataDir, "independent");
  await file.saveAs(`${dir}.zip`);
  execFileSync("unzip", ["-qq", `${dir}.zip`, "-d", dir]);
  const read = (name) => fs.readFileSync(path.join(dir, name));
  const raw = read("manifest.json").toString();
  const index = read("index.html").toString();
  const manifest = JSON.parse(raw);
  assert.equal(manifest.session_id, id);
  assert.deepEqual(manifest.reports, saved.reports);
  assert.deepEqual(manifest.score, saved.score);
  assert.deepEqual(
    manifest.groups.map((g) => g.text),
    [saved.messages[0].text],
  );
  const answers = manifest.groups[0].answers;
  assert.deepEqual(
    answers.map((a) => a.text),
    saved.messages.slice(1).map((m) => m.text),
  );
  const clip = `audio/${saved.messages[1].id}.wav`;
  assert.equal(answers[0].file, clip);
  assert.ok(read(clip).equals(wav), "retained WAV changed");
  assert.deepEqual(
    fs
      .readdirSync(dir, { recursive: true })
      .filter((s) => s !== "audio")
      .sort(),
    [clip, "index.html", "manifest.json"],
  );
  for (const value of excluded)
    assert.ok(!(index + raw).includes(value), "foreign data in offline copy");
  const offline = await p.context().browser().newContext({ offline: true });
  try {
    const page = await offline.newPage();
    await page.goto(pathToFileURL(path.join(dir, "index.html")).href);
    for (const { text } of saved.messages) await visible(page, text);
    await visible(page, "总分 86");
    const elapsed = await page.locator("audio").evaluate(async (el) => {
      await el.play();
      await new Promise((resolve, reject) => {
        el.onended = resolve;
        el.onerror = reject;
        setTimeout(() => reject(Error("offline playback timeout")), 5000);
      });
      return el.currentTime;
    });
    assert.ok(elapsed > 0.9 && elapsed < 1.15);
  } finally {
    await offline.close();
  }
}

module.exports = async function verifyRetakeDeletion({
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
}) {
  const report = p.getByTestId("score-reports");
  const dialog = p.getByRole("dialog");
  const origin = p.getByTestId("retake-origin");
  const endpoint = (id, suffix = "") =>
    new URL(`/sessions/${id}${suffix}`, p.url()).href;
  const get = async (id, suffix = "", status = 200) => {
    const res = await p.request.get(endpoint(id, suffix));
    assert.equal(res.status(), status, suffix);
    return res;
  };
  const audio = (info) =>
    `/messages/${info.messages.find((m) => m.audio).id}/audio`;
  const pair = `/comparison/${source}`;
  const compare = async (id) => (await get(id, pair)).json();
  const list = async (...ids) =>
    assert.deepEqual(
      (await history()).map((r) => r.session_id),
      ids,
    );
  const remove = async (id, cancel) => {
    await click(p, "删除整场");
    await visible(dialog, id);
    await visible(dialog, "与本场相关的重练关联和对照也会移除");
    await visible(dialog, "其他会话各自的题面、回答、录音和报告");
    assert.ok(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth));
    await click(dialog, cancel ? "取消删除" : "确认删除整场");
    await dialog.waitFor({ state: "hidden" });
    if (!cancel) await row(id).waitFor({ state: "detached" });
  };
  const gone = async (info, retake) => {
    const id = info.session_id;
    for (const suffix of ["", audio(info), "/export"])
      await get(id, suffix, 404);
    await get(retake, pair, 404);
    assert.equal(
      (
        await p.request.put(endpoint(retake, pair), {
          data: { source_version: 1, retake_version: 1 },
        })
      ).status(),
      404,
    );
  };
  // The first retake already uses original v2 (+4). Start another from v1.
  await p.evaluate(() => {
    window.allowed = true;
  });
  for (const kind of ["llm", "mic", "playback", "asr", "tts"])
    await check(p, kind);
  await row(source).click();
  await report.getByLabel("评分报告版本").selectOption("1");
  await click(report.locator("[data-evaluation]").last(), "重练此题");
  await click(dialog, "语音重练");
  await visible(p.getByTestId("opening"), "首题播报完成");
  const discarded = "第二次重练，断网也能查题，另存草稿。";
  await speak(660, discarded);
  await click(p, "结束会话");
  const other = await score(77, 76, true);
  await click(p, "对照两次回答");
  const delta = dialog.getByTestId("comparison-delta");
  await visible(delta, "+6");
  await dialog.getByLabel("原场报告版本").selectOption("2");
  await visible(delta, "-2");
  await click(dialog, "关闭对照");
  const a = await detail(source);
  const b = await detail(child);
  const c = await detail(other);
  assert.deepEqual(c.retake, b.retake);
  assert.equal(b.retake.report_version, 1);
  const savedB = await compare(child);
  const savedC = await compare(other);
  assert.equal(savedB.dimensions[0].delta, 4);
  assert.equal(savedC.dimensions[0].delta, -2);
  const wav = await (await get(child, audio(b))).body();
  assert.ok(!wav.equals(await (await get(other, audio(c))).body()));
  const removals = [];
  p.on("request", (r) => {
    if (r.method() === "DELETE") removals.push(r.postDataJSON());
  });
  await p.setViewportSize({ width: 375, height: 812 });
  await remove(other, true);
  await row(source).click();
  await visible(report, "总分：92.0");
  await remove(source, true);
  assert.deepEqual(removals, []);
  await list(other, child, source);
  for (const item of [a, b, c])
    assert.deepEqual(await detail(item.session_id), item);
  assert.deepEqual(await compare(child), savedB);
  assert.deepEqual(await compare(other), savedC);

  const observer = await p.context().newPage();
  await observer.goto(p.url());
  const link = (id) =>
    observer.locator(`button.history-item[title="会话 ${id}"]`);
  const selected = observer.getByTestId("history-detail");
  await visible(observer.getByTestId("current-score"), "总分：77.0");
  await link(source).click();
  await visible(selected, "总分：92.0");
  await row(other).click();
  await visible(report, "总分：77.0");
  await remove(other, false);
  await link(other).waitFor({ state: "detached" });
  await gone(c, other);
  await list(child, source);
  assert.deepEqual(await detail(source), a);
  assert.deepEqual(await detail(child), b);
  assert.deepEqual(await compare(child), savedB);
  for (const id of [source, child]) {
    const preview = await (await get(id, "/export")).text();
    assert.ok(!preview.includes(other) && !preview.includes(discarded));
  }
  await row(child).click();
  await visible(origin, source);
  await click(p, "对照两次回答");
  await visible(delta, "+4");
  await p.evaluate(observe, `(${meter.toString()})()`);
  async function play(container, hz) {
    await click(container, "回听原声");
    const playing = button(container, "停止回听");
    await playing.waitFor();
    await playing.waitFor({ state: "hidden" });
    verifyMarker(await p.evaluate(() => window.rendered.at(-1)), hz);
  }
  await play(dialog.getByTestId("answers-source"), 440);
  await play(dialog.getByTestId("answers-retake"), 880);
  await click(dialog, "关闭对照");

  // Hold a first (uncached) B detail containing A until the observer sees
  // A disappear from history. Neither A nor a dead comparison may reappear.
  const release = gate();
  let old;
  await observer.route(
    endpoint(child),
    async (route) => {
      const response = await route.fetch();
      old = await response.json();
      await release.promise;
      await route.fulfill({ response });
    },
    { times: 1 },
  );
  await link(child).click();
  await wait(() => old, "in-flight retake detail");
  assert.deepEqual(old, b);
  await row(source).click();
  await visible(report, "总分：92.0");
  await remove(source, false);
  await link(source).waitFor({ state: "detached" });
  release.release();
  await visible(selected, "总分：86.0");
  assert.equal(
    await observer.getByTestId("retake-origin").count(),
    0,
    "late detail restored a deleted source",
  );
  assert.equal(await button(observer, "对照两次回答").count(), 0);
  await observer.close();
  assert.deepEqual(
    removals,
    [other, source].map((session_id) => ({ session_id, scope: "session" })),
  );
  const { retake: _removed, ...independent } = b;
  await list(child);
  await gone(a, child);
  assert.deepEqual(await detail(child), independent);
  await restart();
  await p.reload();
  await visible(report, "总分：86.0");
  await list(child);
  await gone(a, child);
  await gone(c, other);
  assert.deepEqual(await detail(child), independent);
  assert.equal(await p.locator("button.history-item").count(), 1);
  await row(child).click();
  await visible(p.getByTestId("history-detail"), child);
  assert.equal(await origin.count(), 0);
  assert.equal(await button(p, "对照两次回答").count(), 0);
  const excluded = [
    source,
    other,
    discarded,
    "原回答",
    "无关项目经历",
    "说出选型代价",
    "分差",
  ];
  for (const value of excluded)
    assert.ok(!(await p.locator("body").innerText()).includes(value));
  await p.evaluate(observe, `(${meter.toString()})()`);
  await play(p.locator(`[data-answer="${b.messages[1].id}"]`), 880);
  await download(p, dataDir, b, wav, excluded);
  console.log(
    "PASS",
    mode,
    "two retakes: cancel, remove sibling, +4 and both voices, delayed detail, remove source, restart, independent report and offline WAV",
  );
};
