// Browser verification for #51: first-run configuration, credential handling,
// save validation and rollback, and old/new connection configuration.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const {
  check,
  click,
  visible,
  wait,
  savePractice,
} = require("./browser-fixture.cjs");

const markers = [
  "old-llm-private-marker",
  "old-asr-private-marker",
  "old-tts-private-marker",
];

function assertNoMarkers(value, where) {
  for (const marker of markers)
    assert.ok(!value.includes(marker), `${where} exposed a credential`);
}

function apiURL(p, pathname) {
  return new URL(pathname, p.url()).href;
}

async function getConfig(p) {
  const response = await p.request.get(apiURL(p, "/config"));
  assert.equal(response.status(), 200);
  const text = await response.text();
  assertNoMarkers(text, "GET /config");
  return { json: JSON.parse(text), text };
}

async function getPractice(p, id = "default") {
  const response = await p.request.get(apiURL(p, `/practice-configs/${id}`));
  assert.equal(response.status(), 200);
  return response.json();
}

module.exports = async function verifyConfigSave({
  p,
  mode,
  state,
  restart,
  url,
  dataDir,
  configPath,
}) {
  const initial = await getConfig(p);
  const baseURL = initial.json.llm.base_url;
  const configDir = path.dirname(configPath);
  const modelConfig = (overrides = {}) => ({
    llm: {
      provider: "openai",
      base_url: baseURL,
      model: "original",
      api_key: markers[0],
      ...overrides.llm,
    },
    asr: {
      provider: "openai",
      base_url: baseURL,
      model: "asr-local",
      api_key: markers[1],
      ...overrides.asr,
    },
    tts: {
      playback_mode: "whole",
      provider: "openai",
      base_url: baseURL,
      model: "tts-local",
      api_key: markers[2],
      voice: "local",
      format: "pcm",
      sample_rate: 24000,
      ...overrides.tts,
    },
    vad: {
      threshold: 500,
      silence_ms: 600,
      sample_rate: 16000,
      ...overrides.vad,
    },
    interview: overrides.interview ?? {
      persona: "original interviewer",
      rubric: [{ name: "depth", weight: 1, criteria: "original criteria" }],
      question_bank: ["original question", "second original question"],
    },
  });
  const writeConfig = (value) => {
    fs.mkdirSync(configDir, { recursive: true });
    if (value === undefined) {
      fs.rmSync(configPath, { force: true });
      return;
    }
    fs.writeFileSync(configPath, JSON.stringify(value, null, 2));
  };
  const clearData = () => {
    for (const name of fs.readdirSync(dataDir))
      if (name.startsWith("ainterview.db"))
        fs.rmSync(path.join(dataDir, name), { force: true });
    fs.rmSync(path.join(dataDir, "audio"), { recursive: true, force: true });
  };
  const waitPage = async (page) => {
    await page.getByTestId("config").waitFor();
    await visible(page, "双工通道已连接");
    await page
      .getByTestId("practice-config")
      .getByLabel("当前练习配置")
      .waitFor();
  };
  const resetWith = async (config, freshDb = true) => {
    await restart(() => {
      if (freshDb) clearData();
      writeConfig(config);
    });
    await p.reload();
    await waitPage(p);
  };
  const panel = p.getByTestId("practice-config");
  const rows = panel.locator(".rubric-edit-row");
  const bank = panel.getByLabel("题目库");
  const pending = async (page) => {
    for (const kind of ["llm", "asr", "tts", "mic", "playback"]) {
      const row = page.getByTestId(`check-${kind}`);
      await wait(
        async () =>
          (await row.locator(".check-state").innerText()) === "待检查",
        `pending ${kind}`,
      );
    }
  };
  const lastChat = () => ({
    model: state.models.at(-1),
    auth: state.auths.at(-1),
  });
  const practice = async (page, answer, overall, expectedModel) => {
    const openings = state.openings.length;
    const scores = state.scores.length;
    await click(page, "开始会话");
    await visible(page, "进行中 · 控制页");
    await wait(() => state.openings.length === openings + 1, "opening");
    assert.equal(lastChat().model, expectedModel);
    assert.equal(lastChat().auth, `Bearer ${markers[0]}`);
    const opening = state.openings.at(-1).content;
    await visible(page.getByTestId("transcript"), opening);
    await page.getByPlaceholder("输入消息…").fill(answer);
    await click(page, "发送");
    await visible(page.getByTestId("transcript"), `追问 ${answer}`);
    assert.equal(lastChat().model, expectedModel);
    assert.equal(lastChat().auth, `Bearer ${markers[0]}`);
    await click(page, "结束会话");
    await wait(() => state.scores.length === scores + 1, "scoring");
    const entry = state.scores.at(-1);
    assert.equal(entry.model, expectedModel);
    entry.release({
      overall,
      dimensions: [{ name: "depth", score: overall }],
    });
    await visible(
      page.getByTestId("current-score"),
      `总分：${overall.toFixed(1)}`,
    );
  };

  // Enter the page from each supported empty or partial configuration.
  const legacyInterview = {
    persona: "legacy interviewer",
    rubric: [{ name: "depth" }],
    question_bank: ["legacy question"],
  };
  const variants = [
    { name: "no config file", config: undefined, bank: "", rubric: 0 },
    {
      name: "missing rubric",
      config: { interview: { question_bank: ["existing question"] } },
      bank: "existing question",
      rubric: 0,
    },
    {
      name: "missing question bank",
      config: {
        interview: {
          rubric: [
            { name: "depth", weight: 0.7, criteria: "existing criteria" },
          ],
        },
      },
      bank: "",
      rubric: 1,
      values: [["depth", "0.7", "existing criteria"]],
    },
    {
      name: "explicit null lists",
      config: { interview: { rubric: null, question_bank: null } },
      bank: "",
      rubric: 0,
    },
    {
      name: "empty arrays",
      config: { interview: { rubric: [], question_bank: [] } },
      bank: "",
      rubric: 0,
    },
    {
      name: "legacy config",
      config: { interview: legacyInterview },
      bank: "legacy question",
      rubric: 1,
      values: [["depth", "0", ""]],
      legacy: true,
    },
    {
      name: "legacy response",
      config: { interview: legacyInterview },
      bank: "legacy question",
      rubric: 1,
      values: [["depth", "0", ""]],
      legacy: true,
      legacyResponse: true,
    },
  ];
  for (const variant of variants) {
    if (variant.legacyResponse) {
      await p.route("**/config", async (route) => {
        if (route.request().method() !== "GET") return route.continue();
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            llm: { provider: "", base_url: "", model: "", api_key_set: false },
            asr: { provider: "", base_url: "", model: "", api_key_set: false },
            tts: {
              provider: "",
              base_url: "",
              model: "",
              api_key_set: false,
              voice: "",
              format: "",
              sample_rate: 0,
            },
            vad: { threshold: 0, silence_ms: 0, sample_rate: 0 },
            interview: {
              persona: "legacy interviewer",
              rubric: null,
              question_bank: null,
            },
          }),
        });
      });
    }
    const requests = state.requests;
    await resetWith(variant.config);
    try {
      assert.equal(
        state.requests,
        requests,
        `${variant.name} called a model on load`,
      );
      await pending(p);
      assert.equal(await rows.count(), variant.rubric);
      assert.equal(await bank.inputValue(), variant.bank);
      for (const [index, [name, weight, criteria]] of (
        variant.values ?? []
      ).entries()) {
        const row = rows.nth(index);
        assert.equal(await row.getByPlaceholder("维度名").inputValue(), name);
        assert.equal(
          await row.locator('input[type="number"]').inputValue(),
          weight,
        );
        assert.equal(
          await row.getByPlaceholder("评分标准").inputValue(),
          criteria,
        );
      }
      if (variant.legacyResponse) {
        await p.unroute("**/config");
        assert.equal(await p.getByLabel("回复播报方式").inputValue(), "whole");
        assert.equal(
          await p.getByTestId("config-llm").getByLabel("Base URL").inputValue(),
          "",
        );
      }
      // Both lists can be edited and saved; existing entries remain.
      if (variant.legacy) {
        const row = rows.nth(0);
        await row.locator('input[type="number"]').fill("1");
        await row.getByPlaceholder("评分标准").fill("legacy criteria");
      }
      const before = await rows.count();
      await click(panel, "添加练习评分维度");
      const added = rows.nth(before);
      await added.getByPlaceholder("维度名").fill("clarity");
      await added.locator('input[type="number"]').fill("0.5");
      await added.getByPlaceholder("评分标准").fill("clarity criteria");
      const beforeBank = variant.bank ? `${variant.bank}\n` : "";
      await bank.fill(`${beforeBank}added question`);
      const saved = await savePractice(p, "PUT");
      assert.equal(saved.rubric.length, before + 1);
      assert.equal(saved.rubric.at(-1).name, "clarity");
      assert.equal(saved.rubric.at(-1).weight, 0.5);
      assert.equal(saved.rubric.at(-1).criteria, "clarity criteria");
      assert.deepEqual(
        saved.question_bank,
        variant.bank
          ? [...variant.bank.split("\n"), "added question"]
          : ["added question"],
      );
      if (variant.legacy)
        assert.deepEqual(saved.rubric[0], {
          name: "depth",
          weight: 1,
          criteria: "legacy criteria",
        });
      if (variant.values && !variant.legacy)
        assert.deepEqual(saved.rubric[0], {
          name: "depth",
          weight: 0.7,
          criteria: "existing criteria",
        });
      assert.equal(
        state.requests,
        requests,
        `${variant.name} contacted a model`,
      );
      console.log("PASS", mode, "first-run entry:", variant.name);
    } finally {
      if (variant.legacyResponse) await p.unroute("**/config");
    }
  }

  // Save weights, criteria and a multi-line question bank; then verify the
  // page, configuration query and a Core restart all agree.
  const practiceRequests = state.requests;
  await resetWith(undefined);
  assert.equal(state.requests, practiceRequests);
  await panel.getByLabel("配置名称").fill("首次配置");
  await panel.getByLabel("面试官角色").fill("detailed interviewer");
  await bank.fill("第一题\n第二题\n第三题");
  for (const [name, weight, criteria] of [
    ["depth", "0.6", "深度标准"],
    ["clarity", "0.4", "清晰标准"],
  ]) {
    await click(panel, "添加练习评分维度");
    const row = rows.nth((await rows.count()) - 1);
    await row.getByPlaceholder("维度名").fill(name);
    await row.locator('input[type="number"]').fill(weight);
    await row.getByPlaceholder("评分标准").fill(criteria);
  }
  const firstSaved = await savePractice(p, "PUT");
  const expectedPractice = {
    name: "首次配置",
    persona: "detailed interviewer",
    rubric: [
      { name: "depth", weight: 0.6, criteria: "深度标准" },
      { name: "clarity", weight: 0.4, criteria: "清晰标准" },
    ],
    question_bank: ["第一题", "第二题", "第三题"],
  };
  for (const key of Object.keys(expectedPractice))
    assert.deepEqual(firstSaved[key], expectedPractice[key]);
  const assertPracticeUI = async () => {
    assert.equal(
      await panel.getByLabel("配置名称").inputValue(),
      expectedPractice.name,
    );
    assert.equal(
      await panel.getByLabel("面试官角色").inputValue(),
      expectedPractice.persona,
    );
    assert.equal(
      await bank.inputValue(),
      expectedPractice.question_bank.join("\n"),
    );
    assert.equal(await rows.count(), 2);
    for (const [index, dimension] of expectedPractice.rubric.entries()) {
      const row = rows.nth(index);
      assert.equal(
        await row.getByPlaceholder("维度名").inputValue(),
        dimension.name,
      );
      assert.equal(
        await row.locator('input[type="number"]').inputValue(),
        String(dimension.weight),
      );
      assert.equal(
        await row.getByPlaceholder("评分标准").inputValue(),
        dimension.criteria,
      );
    }
  };
  const pickPractice = (value) =>
    Object.fromEntries(
      Object.keys(expectedPractice).map((key) => [key, value[key]]),
    );
  assert.deepEqual(pickPractice(await getPractice(p)), expectedPractice);
  await p.reload();
  await waitPage(p);
  await assertPracticeUI();
  await restart();
  await p.reload();
  await waitPage(p);
  await assertPracticeUI();
  assert.deepEqual(pickPractice(await getPractice(p)), expectedPractice);
  assert.equal(
    state.requests,
    practiceRequests,
    "practice config change called a model",
  );
  console.log("PASS", mode, "practice save, reload, query and restart");

  // Credentials stay on the server when left blank and never reach the page
  // or error messages.
  await resetWith(modelConfig());
  const oldConfig = await getConfig(p);
  assert.equal(oldConfig.json.llm.model, "original");
  assert.equal(oldConfig.json.llm.api_key, undefined);
  for (const key of ["llm", "asr", "tts"]) {
    const block = p.getByTestId(`config-${key}`);
    const input = block.getByLabel("API Key");
    assert.equal(await input.inputValue(), "");
    assert.equal(
      await input.getAttribute("placeholder"),
      "已配置，留空保持不变",
    );
  }
  assert.ok(oldConfig.json.llm.api_key_set);
  assert.ok(oldConfig.json.asr.api_key_set);
  assert.ok(oldConfig.json.tts.api_key_set);
  assertNoMarkers(await p.content(), "page");
  await pending(p);
  await check(p, "llm");
  assert.equal(lastChat().model, "original");
  assert.equal(lastChat().auth, `Bearer ${markers[0]}`);
  state.failMarker = markers[0];
  const modelCount = state.models.length;
  await p.getByTestId("check-llm").getByRole("button").click();
  await visible(p.getByTestId("check-llm"), "认证未通过");
  assertNoMarkers(await p.content(), "provider error page");
  assert.equal(state.models.length, modelCount);
  state.failMarker = undefined;
  await p.getByTestId("check-llm").getByRole("button").click();
  await visible(p.getByTestId("check-llm"), "可用");
  assert.equal(lastChat().model, "original");
  console.log("PASS", mode, "credentials retained, redacted and sanitized");

  // Invalid saves keep the old runtime, file and query value.
  const configDirBefore = fs.readFileSync(configPath, "utf8");
  const expectConfigError = async (status, message) => {
    const [response] = await Promise.all([
      p.waitForResponse(
        (r) =>
          r.request().method() === "PUT" &&
          new URL(r.url()).pathname === "/config",
      ),
      click(p, "保存配置"),
    ]);
    assert.equal(response.status(), status);
    const text = await response.text();
    assertNoMarkers(text, "PUT /config error");
    assert.match(text, new RegExp(message));
    const alert = p.locator(".config-actions .error");
    await alert.waitFor();
    await wait(
      async () => (await alert.innerText()).includes(message),
      `config error ${message}`,
    );
    assertNoMarkers(await alert.innerText(), "config error alert");
    assertNoMarkers(await p.locator("body").innerText(), "config error page");
    const current = await getConfig(p);
    assert.equal(current.json.llm.model, "original");
    assert.equal(current.json.llm.base_url, baseURL);
    assert.equal(fs.readFileSync(configPath, "utf8"), configDirBefore);
    return current;
  };
  const llm = p.getByTestId("config-llm");
  const asr = p.getByTestId("config-asr");
  const tts = p.getByTestId("config-tts");
  const llmURL = llm.getByLabel("Base URL");
  const asrURL = asr.getByLabel("Base URL");
  const ttsURL = tts.getByLabel("Base URL");
  await asr.locator("summary").click();
  await tts.locator("summary").click();
  const originalURLs = {
    llm: await llmURL.inputValue(),
    asr: await asrURL.inputValue(),
    tts: await ttsURL.inputValue(),
  };
  await llmURL.fill("http://127.0.0.1:65536/v1");
  await expectConfigError(400, "端口范围为 1–65535");
  assert.equal(await llmURL.inputValue(), "http://127.0.0.1:65536/v1");
  await llmURL.fill(originalURLs.llm);

  await asrURL.fill(`http://user:${markers[0]}@127.0.0.1:9999/v1`);
  await expectConfigError(400, "不含账号");
  await asrURL.fill(originalURLs.asr);

  await ttsURL.fill(`http://127.0.0.1:9999/v1?key=${markers[0]}`);
  await expectConfigError(400, "查询参数");
  await ttsURL.fill(originalURLs.tts);

  const vad = p.locator("details", { hasText: "语音判停 · VAD" });
  await vad.locator("summary").click();
  const vadRate = vad.getByLabel("Sample Rate");
  await vadRate.fill("44100");
  await expectConfigError(
    400,
    "vad.sample_rate 仅支持 8000、12000、16000、24000 或 48000 Hz",
  );
  await vadRate.fill("16000");

  const format = tts.getByLabel("Format");
  await format.fill("mp3");
  await expectConfigError(400, "tts.format 仅支持 pcm");
  await format.fill("pcm");

  // Simulate a write failure by making only the config directory read-only.
  await llm.getByLabel("Model", { exact: true }).fill("blocked-write");
  fs.chmodSync(configDir, 0o500);
  try {
    await expectConfigError(500, "无法写入配置文件，请检查目录权限");
    await practice(p, "old connection after failed write", 81, "original");

    // A new connection still uses the old config too.
    const next = await p.context().newPage();
    try {
      await next.goto(url);
      await waitPage(next);
      await check(next, "llm");
      assert.equal(lastChat().model, "original");
      assert.equal(lastChat().auth, `Bearer ${markers[0]}`);
      await practice(next, "new connection after failed write", 82, "original");
    } finally {
      await next.close();
    }

    await restart();
    await p.reload();
    await waitPage(p);
    const restarted = await getConfig(p);
    assert.equal(restarted.json.llm.model, "original");
    assert.equal(restarted.json.llm.base_url, baseURL);
    assert.equal(fs.readFileSync(configPath, "utf8"), configDirBefore);
    console.log(
      "PASS",
      mode,
      "invalid saves and write failure keep old config",
    );
  } finally {
    fs.chmodSync(configDir, 0o700);
  }

  // A corrected save takes effect for new connections; the connection kept
  // open before the save continues with the old config until it disconnects.
  const oldPage = await p.context().newPage();
  await oldPage.goto(url);
  await waitPage(oldPage);
  await check(oldPage, "llm");
  assert.equal(lastChat().model, "original");
  await llm.getByLabel("Model", { exact: true }).fill("corrected");
  let savedBody;
  await p.route("**/config", async (route) => {
    if (route.request().method() !== "PUT") return route.continue();
    const response = await route.fetch();
    const body = await response.text();
    savedBody = { status: response.status(), body };
    await route.fulfill({
      status: response.status(),
      contentType: "application/json",
      body,
    });
  });
  try {
    await Promise.all([p.waitForEvent("load"), click(p, "保存配置")]);
  } finally {
    await p.unroute("**/config");
  }
  assert.equal(savedBody.status, 200);
  assertNoMarkers(savedBody.body, "PUT /config response");
  assert.match(savedBody.body, /"api_key_set":true/);
  assert.match(savedBody.body, /"model":"corrected"/);
  await waitPage(p);
  await pending(p);
  const corrected = await getConfig(p);
  assert.equal(corrected.json.llm.model, "corrected");
  assert.equal(corrected.json.llm.api_key_set, true);
  assert.equal(corrected.json.asr.api_key_set, true);
  assert.equal(corrected.json.tts.api_key_set, true);
  const file = fs.readFileSync(configPath, "utf8");
  assert.match(file, /model: corrected/);
  for (const marker of markers)
    assert.ok(file.includes(marker), "saved key lost");
  assertNoMarkers(await p.content(), "page after save");
  for (const key of ["llm", "asr", "tts"]) {
    assert.equal(
      await p.getByTestId(`config-${key}`).getByLabel("API Key").inputValue(),
      "",
    );
  }
  await check(p, "llm");
  assert.equal(lastChat().model, "corrected");
  assert.equal(lastChat().auth, `Bearer ${markers[0]}`);

  const recheck = state.models.length;
  await oldPage.getByTestId("check-llm").getByRole("button").click();
  await wait(() => state.models.length === recheck + 1, "old connection check");
  await visible(oldPage.getByTestId("check-llm"), "可用");
  assert.equal(lastChat().model, "original");
  assert.equal(lastChat().auth, `Bearer ${markers[0]}`);
  await practice(oldPage, "kept old connection", 83, "original");
  await practice(p, "fresh new connection", 88, "corrected");
  await oldPage.close();

  await restart();
  await p.reload();
  await waitPage(p);
  assert.equal((await getConfig(p)).json.llm.model, "corrected");
  console.log(
    "PASS",
    mode,
    "corrected save resets checks, isolates old/new connections and persists",
  );
};
