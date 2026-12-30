// Start the previous installed Core in a fresh HOME. Keep it stopped while
// upgrading and compare full public responses, including downloadable audio.
const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const { check, click, prepare, visible } = require("./browser-fixture.cjs");
const { gate, microphone } = require("./verify-m1.cjs");
const { meter, observe, verifyMarker } = require("./audio-meter.cjs");

module.exports = async function upgradeMac({
  mode,
  home,
  previous,
  address,
  url,
  service,
  ctx,
  launch,
  stop,
  ready,
  exitCode,
}) {
  const profile = path.join(home, "Library/Application Support/ainterview");
  const active = path.join(profile, "current");
  const get = async (endpoint, status = 200) => {
    const res = await fetch(url + endpoint);
    assert.equal(res.status, status, endpoint);
    if (status === 200)
      return endpoint.endsWith("/audio")
        ? Buffer.from(await res.arrayBuffer())
        : res.json();
  };
  const history = () => get("sessions");
  const detail = (id) => get(`sessions/${id}`);
  const remove = async (id, scope) => {
    const response = await fetch(`${url}sessions/${id}/deletion`, {
      method: "DELETE",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ session_id: id, scope }),
    });
    assert.equal(response.status, 200);
  };
  let owner = launch(previous);
  await ready(owner);
  assert.equal(
    fs.existsSync(active),
    false,
    "Expected the slice 44 app as second argument",
  );
  const p = await ctx.newPage();
  const row = (id) => p.locator(`button.history-item[title="会话 ${id}"]`);
  await p.goto(address);
  await prepare(p, `http://127.0.0.1:${service.server.address().port}/v1`);
  const restart = async () => {
    await stop(owner);
    await visible(p, "重连中");
    owner = launch(previous);
    await ready(owner);
    await visible(p, "双工通道已连接");
  };
  await require("./comparison.cjs")({
    mode,
    p,
    state: service.state,
    history,
    detail,
    row,
    restart,
    gate,
    microphone,
    result: (n) => ({ overall: n, dimensions: [{ name: "depth", score: n }] }),
    upgrade: async ({ source, child, speak, score }) => {
      const dialog = p.getByRole("dialog");
      await p.evaluate(() => {
        window.allowed = true;
      });
      for (const kind of ["llm", "mic", "playback", "asr", "tts"])
        await check(p, kind);
      await row(source).click();
      await p
        .getByTestId("score-reports")
        .getByLabel("评分报告版本")
        .selectOption("1");
      await click(p.locator("[data-evaluation]").last(), "重练此题");
      await click(dialog, "语音重练");
      await visible(p.getByTestId("opening"), "首题播报完成");
      await speak(660, "丢弃的重练，断网也能查题。");
      await click(p, "结束会话");
      const dropped = await score(77, 76, true);
      await click(p, "对照两次回答");
      await dialog.getByLabel("原场报告版本").selectOption("2");
      await visible(dialog.getByTestId("comparison-delta"), "-2");
      await click(dialog, "关闭对照");
      await p.close();
      const res = await fetch(`${url}practice-configs`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name: "乙",
          persona: "另一位面试官",
          rubric: [],
          question_bank: ["第二题"],
        }),
      });
      assert.equal(res.status, 201);
      await remove(dropped, "session");
      await remove(source, "audio");
      const snapshot = async () => {
        const a = await detail(source);
        const b = await detail(child);
        const audioPath = (id) => `sessions/${id}/messages/`;
        const pair = (id) => `sessions/${id}/comparison/${source}`;
        await get(`sessions/${dropped}`, 404);
        await get(pair(dropped), 404);
        await get(
          `${audioPath(source) + a.messages.find((m) => m.audio).id}/audio`,
          404,
        );
        return {
          a,
          b,
          history: await history(),
          practices: await get("practice-configs"),
          config: await get("config"),
          pair: await get(pair(child)),
          wav: await get(`${audioPath(child) + b.messages[1].id}/audio`),
          original: await get(`sessions/${source}/export`),
          retake: await get(`sessions/${child}/export`),
        };
      };
      const expected = await snapshot();
      assert.equal(expected.practices.length, 2);
      assert.equal(expected.history.length, 2);
      assert.equal(expected.a.reports.length, 2);
      assert.equal(expected.a.recording_deleted, true);
      assert.equal(expected.original.clip_count, 0);
      assert.equal(expected.retake.clip_count, 1);
      assert.equal(expected.pair.dimensions[0].delta, 4);
      const incompatible = launch();
      await exitCode(incompatible, 1);
      assert.match(incompatible.error, /不兼容/);
      await stop(owner);
      const names = ["config.yaml", "ainterview.db", `audio/${child}.pcm`];
      const originals = () =>
        names.map((name) => fs.readFileSync(path.join(profile, name)));
      const before = originals();
      fs.chmodSync(profile, 0o500);
      try {
        const denied = launch();
        await exitCode(denied, 1);
        assert.match(denied.error, /权限/);
        assert.ok(!fs.existsSync(active));
      } finally {
        fs.chmodSync(profile, 0o700);
      }
      assert.deepEqual(originals(), before);
      for (let attempt = 0; attempt < 2; attempt++) {
        owner = launch();
        await ready(owner);
        assert.deepEqual(await snapshot(), expected);
        const page = await ctx.newPage();
        await page.goto(address);
        await visible(page, "双工通道已连接");
        await page
          .locator(`button.history-item[title="会话 ${child}"]`)
          .click();
        const compare = page.getByRole("dialog");
        await click(page, "对照两次回答");
        await visible(compare.getByTestId("comparison-delta"), "+4");
        await page.evaluate(observe, `(${meter.toString()})()`);
        const answer = compare.getByTestId("answers-retake");
        await click(answer, "回听原声");
        const playing = answer.getByRole("button", { name: "停止回听" });
        await playing.waitFor();
        await playing.waitFor({ state: "hidden" });
        verifyMarker(await page.evaluate(() => window.rendered.at(-1)), 880);
        await click(compare, "关闭对照");
        await click(page, "导出本场");
        const [download] = await Promise.all([
          page.waitForEvent("download"),
          click(compare, "确认下载 ZIP"),
        ]);
        const file = await download.path();
        const read = (name) => execFileSync("unzip", ["-p", file, name]);
        assert.deepEqual(JSON.parse(read("manifest.json")), expected.retake);
        assert.deepEqual(
          read(`audio/${expected.b.messages[1].id}.wav`),
          expected.wav,
        );
        await page.close();
        await stop(owner);
        assert.deepEqual(originals(), before);
      }
      assert.equal(service.state.scores.length, 4);
      console.log(
        "PASS",
        mode,
        "macOS upgrade: old app conflict, denied directory, retry, two practices, history, version selection, comparison, deletions, 880 Hz, ZIP and restart",
      );
    },
  });
};
