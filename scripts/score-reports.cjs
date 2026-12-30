// Only the per-codec temporary directory is seeded with a pre-report database.
const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const { pathToFileURL } = require("node:url");
const {
  click,
  visible,
  wait,
  savePractice,
  rerunOpening,
} = require("./browser-fixture.cjs");

const legacy = "1700000000000000000";
function seed(dir) {
  execFileSync("sqlite3", [
    path.join(dir, "ainterview.db"),
    `
    CREATE TABLE sessions(id TEXT PRIMARY KEY,started_at INTEGER,ended_at INTEGER);
    CREATE TABLE scores(id INTEGER PRIMARY KEY AUTOINCREMENT,session_id TEXT,overall REAL,created_at INTEGER);
    CREATE TABLE dimension_scores(id INTEGER PRIMARY KEY AUTOINCREMENT,session_id TEXT,name TEXT,score REAL);
    INSERT INTO sessions VALUES ('${legacy}',1700000000000,1700000002000);
    INSERT INTO scores VALUES(8,'${legacy}',0,1700000002100);
    INSERT INTO dimension_scores VALUES(11,'${legacy}','旧维度',36);
  `,
  ]);
}

async function verifyReports({
  p,
  mode,
  state,
  history,
  detail,
  row,
  restart,
  dataDir,
  answer,
  result,
}) {
  const report = p.getByTestId("score-reports");
  const select = report.getByRole("combobox", { name: "评分报告版本" });
  const body = report.locator(".report-body");
  const old = await detail(legacy);
  assert.equal(old.reports.length, 1);
  await row(legacy).click();
  for (const text of [
    "第 1 版",
    "总分：0.0",
    "旧维度",
    "36.0",
    "评分模型 未知",
    "权重 未知",
    "标准 未知",
    "引用原句未知",
    "本版没有可核实的题面，无法重练。",
  ])
    await visible(report, text);
  assert.doesNotMatch(await report.innerText(), /original/);
  await click(p, "关闭历史详情");
  await click(p, "开始会话");
  await visible(p, "进行中 · 控制页");
  await visible(p.getByTestId("transcript"), "首题");
  await answer(p, "主张一");
  await answer(p, "补充二");
  await click(p, "结束会话");
  await wait(() => state.scores.length === 1, "automatic score");
  state.scores[0].release({
    overall: 81,
    dimensions: [{ name: "depth", score: 74 }],
  });
  await visible(report, "总分：81.0");
  const id = (await history())[0].session_id;
  assert.notEqual(id, legacy);
  const first = await detail(id);
  const ids = first.messages.filter((m) => m.role === "user").map((m) => m.id);
  assert.deepEqual(first.reports[0].answer_message_ids, ids);
  assert.equal(ids.length, 2);
  assert.equal(first.reports[0].dimensions[0].weight, 0);
  await visible(body, "权重 0");
  await body.locator("summary").click();
  assert.deepEqual(
    await body.locator("details p").allTextContents(),
    ids.map((n, i) => `发言 ${n}${["主张一", "补充二"][i]}`),
  );

  const panel = p.getByTestId("practice-config");
  await panel.getByPlaceholder("评分标准").fill("unrelated edited criteria");
  await savePractice(p, "PUT");
  await p
    .getByTestId("config-llm")
    .getByLabel("Model", { exact: true })
    .fill("revised");
  await Promise.all([p.waitForEvent("load"), click(p, "保存配置")]);
  await visible(p, "双工通道已连接");
  await visible(body, "评分模型 original");
  await rerunOpening(p);
  await wait(() => state.scores.length === 2, "targeted rerun");
  const rerun = state.scores[1];
  assert.equal(rerun.model, "revised");
  assert.equal(rerun.system, state.scores[0].system);
  assert.deepEqual(rerun.turns, state.scores[0].turns);
  rerun.release({ overall: 92, dimensions: [{ name: "depth", score: 98 }] });
  await visible(body, "总分：92.0");
  const verifyVersion = async (version) => {
    await select.selectOption(String(version));
    const latest = version === 2;
    await visible(body, latest ? "总分：92.0" : "总分：81.0");
    await visible(body, latest ? "评分模型 revised" : "评分模型 original");
    await visible(body, latest ? "98.0" : "74.0");
    await visible(body, "标准 original criteria");
    assert.doesNotMatch(
      await body.innerText(),
      latest ? /74\.0|评分模型 original|unrelated/ : /98\.0|revised|unrelated/,
    );
  };
  await verifyVersion(1);
  await visible(row(id), "总分 92.0");
  await rerunOpening(p);
  await wait(() => state.scores.length === 3, "failed rerun");
  state.scores[2].release(result(120));
  await visible(row(id), "评分失败");
  await visible(row(id), "总分 92.0");
  assert.equal(await select.inputValue(), "1");
  await verifyVersion(2);
  const saved = await detail(id);
  assert.equal(saved.score_status, "failed");
  assert.deepEqual(
    saved.reports.map((r) => r.version),
    [2, 1],
  );
  assert.deepEqual(saved.reports[1], first.reports[0]);
  assert.deepEqual(saved.reports[0].answer_message_ids, ids);
  await row(legacy).click();
  await visible(body, "旧维度");
  await row(id).click();
  await visible(body, "总分：92.0");
  await restart();
  await p.reload();
  await visible(p.getByTestId("history-detail"), id);
  await p.setViewportSize({ width: 375, height: 812 });
  await verifyVersion(1);
  assert.ok(
    await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
  );
  assert.deepEqual((await detail(id)).reports, saved.reports);
  const dialog = p.getByRole("dialog");
  async function download(label) {
    await click(p, "导出本场");
    await visible(dialog, "全部评分报告 · 共 2 版");
    for (const text of [
      "总分 92",
      "总分 81",
      "original criteria",
      "评分模型 revised",
      "保留上次有效成绩",
    ])
      await visible(dialog, text);
    assert.ok(await dialog.evaluate((el) => el.scrollWidth <= el.clientWidth));
    const [file] = await Promise.all([
      p.waitForEvent("download"),
      click(dialog, "确认下载 ZIP"),
    ]);
    const dir = path.join(dataDir, label);
    await file.saveAs(`${dir}.zip`);
    execFileSync("unzip", ["-qq", `${dir}.zip`, "-d", dir]);
    const raw = fs.readFileSync(path.join(dir, "manifest.json"), "utf8");
    const manifest = JSON.parse(raw);
    assert.deepEqual(manifest.reports, saved.reports);
    assert.deepEqual(manifest.score, saved.score);
    assert.doesNotMatch(
      raw,
      /endpoint|127\.0\.0\.1|api_key|original interviewer|original question|unrelated|旧维度/,
    );
    return dir;
  }
  const folder = await download("all-reports");
  const ctx = await p
    .context()
    .browser()
    .newContext({ offline: true, viewport: { width: 375, height: 812 } });
  try {
    const page = await ctx.newPage();
    await page.goto(pathToFileURL(path.join(folder, "index.html")).href);
    for (const [version, model, score] of [
      [1, "original", 81],
      [2, "revised", 92],
    ]) {
      const card = page.getByRole("region", {
        name: `第 ${version} 版评分报告`,
      });
      await visible(card, `总分 ${score}`);
      await visible(card, `模型 ${model}`);
      await visible(card, "权重 0 · 标准 original criteria");
      await card.getByRole("link").last().click();
      await visible(page.locator(":target"), "补充二");
    }
    assert.ok(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    );
  } finally {
    await ctx.close();
  }
  await click(p, "只删录音");
  await click(dialog, "确认只删录音");
  await visible(p, "已删除本场录音。");
  await verifyVersion(1);
  await download("text-reports");
  await click(p, "删除整场");
  await click(dialog, "确认删除整场");
  await row(id).waitFor({ state: "detached" });
  await restart();
  await p.reload();
  await visible(body, "旧维度");
  assert.deepEqual(await detail(legacy), old);
  assert.deepEqual(
    (await history()).map((s) => s.session_id),
    [legacy],
  );
  assert.equal(state.scores.length, 3);
  console.log(
    "PASS",
    mode,
    "legacy unknowns, automatic and rerun versions, failed attempt, selection, restart, 375px, offline ZIP, both deletion scopes",
  );
}
module.exports = { seed, verifyReports };
