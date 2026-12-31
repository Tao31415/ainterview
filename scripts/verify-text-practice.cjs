// #52: real Core + UI, local chat only. Never request physical audio.
const assert = require("node:assert/strict");
const {
  runBrowser,
  wait,
  button,
  click,
  visible,
  check,
} = require("./browser-fixture.cjs");
const { provider, simulatedDevices, gate } = require("./verify-m1.cjs");

const marker = "synthetic-check-marker";
const privateBody = "simulated-provider-diagnostic";
const chat = "/v1/chat/completions";
const models = ["llm", "asr", "tts"];
const others = ["mic", "playback", "asr", "tts"];
const row = (p, key) => p.getByTestId(`check-${key}`);

async function expectFailure(llm, label) {
  await llm
    .getByRole("alert")
    .filter({ hasText: label })
    .waitFor({ timeout: 15000 });
  assert.equal(await llm.locator(".check-state").innerText(), "未通过");
}

function textProvider() {
  const mock = provider();
  const { state, server } = mock;
  state.paths = [];
  server.on("connect", (_req, socket) => {
    state.paths.push("unexpected external request");
    socket.destroy();
  });
  server.on("request", (req) => {
    state.paths.push(req.url);
    if (req.url === chat)
      state.authenticated = req.headers.authorization === `Bearer ${marker}`;
  });
  state.interceptChat = (request, res) => {
    state.lastChat = request;
    if (!state.failure) return false;
    if (state.failure === "timeout") {
      res.on("close", () => {
        state.cancelled = true;
      });
    } else if (state.failure === "blank") {
      res
        .writeHead(200, { "Content-Type": "text/event-stream" })
        .end(
          'data: {"choices":[{"delta":{"content":"  "}}]}\n\ndata: [DONE]\n\n',
        );
    } else {
      res
        .writeHead(state.failure, { "Content-Type": "application/json" })
        .end(JSON.stringify({ error: { message: privateBody + marker } }));
    }
    return true;
  };
  return mock;
}

async function save(p) {
  await Promise.all([p.waitForEvent("load"), click(p, "保存配置")]);
  await visible(p, "双工通道已连接");
  await visible(p.getByTestId("health"), "在线");
  await p.getByLabel("当前练习配置").waitFor();
}

async function prepare(p, address) {
  const llm = p.getByTestId("config-llm");
  await llm.getByLabel("Base URL").fill(address);
  await llm.getByLabel("Model", { exact: true }).fill("loopback");
  await llm.getByLabel("API Key").fill(marker);
  await save(p);
}

async function denyDevices(p) {
  // The preflight plays an oscillator, not the reply's AudioBufferSourceNode.
  await p.evaluate(() => {
    AudioContext.prototype.resume = async () => {
      throw new DOMException("blocked", "NotAllowedError");
    };
  });
  await click(p, "检查麦克风");
  await visible(row(p, "mic"), "麦克风权限被拒绝");
  await click(p, "检查播放");
  await visible(row(p, "playback"), "请允许网站播放声音");
}

async function pending(p, kinds = models) {
  for (const key of kinds) await visible(row(p, key), "待检查");
  assert.ok(await button(p, "开始会话").isDisabled());
}

async function observe(p, state) {
  const llm = row(p, "llm");
  const start = button(p, "开始会话");
  const input = p.getByPlaceholder("输入消息…");
  const transcript = p.getByTestId("transcript");
  const otherRows = () =>
    Promise.all(others.map((key) => row(p, key).innerText()));
  const frames = [];
  const sent = [];
  // Forward real frames, holding the start acknowledgement only when requested.
  let hold;
  let audioFrames = 0;
  await p.routeWebSocket(/\/ws\?/, (socket) => {
    const core = socket.connectToServer();
    socket.onMessage((message) => {
      if (typeof message === "string") sent.push(JSON.parse(message));
      else audioFrames++;
      core.send(message);
    });
    core.onMessage(async (message) => {
      if (typeof message === "string") frames.push(JSON.parse(message));
      else audioFrames++;
      if (hold) await hold.promise;
      socket.send(message);
    });
  });
  const events = (type) =>
    frames.filter((e) => e.type === type).map((e) => e.data);
  const safe = async () => {
    assert.equal(audioFrames, 0, "unexpected duplex audio");
    const output =
      JSON.stringify(frames) + (await p.locator("body").innerText());
    assert.ok(
      !output.includes(marker) && !output.includes(privateBody),
      "provider data leaked",
    );
  };

  async function reconnect() {
    const calls = state.paths.length;
    const outgoing = sent.length;
    const snapshots = events("session.snapshot").length;
    await p.evaluate(() => window.duplex.close());
    await visible(p, "重连中");
    await visible(p.getByTestId("health"), "在线");
    assert.ok(await start.isDisabled());
    await visible(p, "双工通道已连接");
    await wait(
      () => events("session.snapshot").length > snapshots,
      "reconnected snapshot",
    );
    await pending(p);
    assert.equal(state.paths.length, calls);
    assert.equal(sent.length, outgoing);
    return events("session.snapshot").at(-1);
  }

  async function confirmStart() {
    assert.ok(await input.isDisabled());
    hold = gate();
    try {
      await start.click();
      await wait(
        () => events("session.status").length > 0,
        "held start confirmation",
      );
      assert.ok(await input.isDisabled());
      assert.ok(await button(p, "发送").isDisabled());
    } finally {
      hold.release();
      hold = undefined;
    }
  }
  return {
    llm,
    start,
    input,
    transcript,
    otherRows,
    events,
    sent,
    safe,
    reconnect,
    confirmStart,
  };
}

async function verifyChecks({ p, mode, state, history, restart }, wire) {
  const { llm, start, transcript, otherRows, events, sent, safe, reconnect } =
    wire;
  const health = p.getByTestId("health");
  async function noPractice() {
    assert.deepEqual(await history(), []);
    const score = await p.request.get(new URL("/score", p.url()).href);
    assert.equal(score.status(), 404);
    assert.equal(await score.text(), "no score yet\n");
    assert.equal(state.scores.length, 0);
  }
  await restart(async () => {
    await visible(p, "重连中");
    await click(p, "重试 Core 进程");
    await visible(health, "离线");
    await visible(health, "请确认进程已启动并检查端口");
    assert.ok(await start.isDisabled());
    assert.ok(await button(p, "检查对话生成").isDisabled());
  });
  await click(p, "重试 Core 进程");
  await visible(health, "在线");
  await visible(p, "可能产生费用");
  await pending(p, ["llm", ...others]);
  for (const key of ["asr", "tts"]) {
    const form = p.getByTestId(`config-${key}`);
    assert.equal(await form.getByLabel("Base URL").inputValue(), "");
    assert.equal(
      await form.getByLabel("API Key").getAttribute("placeholder"),
      "未配置",
    );
  }
  await wait(() => events("session.snapshot").length > 0, "initial snapshot");
  const first = events("session.snapshot").at(-1);
  assert.equal(first.status, "idle");
  assert.equal(first.session_id, "");
  assert.deepEqual(first.messages, []);
  await noPractice();
  assert.deepEqual(state.paths, []);
  console.log(
    "PASS",
    mode,
    "Core offline, retry, connected with all checks pending",
  );

  await denyDevices(p);
  const denied = await otherRows();
  assert.deepEqual(state.paths, []);
  const cases = [
    [401, "认证未通过"],
    [429, "服务额度不足"],
    [404, "未找到服务或模型"],
    ["blank", "未收到回复"],
    ["timeout", "请求超时"],
  ];
  async function probe(failure, label) {
    const before = state.paths.length;
    state.failure = failure;
    await llm.getByRole("button").click();
    if (failure) {
      await expectFailure(llm, label);
      assert.ok(await start.isDisabled());
      await safe();
    } else {
      await visible(llm, "可用");
      assert.ok(await start.isEnabled());
    }
    assert.deepEqual(
      state.paths.slice(before),
      [chat],
      `one request per click: ${failure}`,
    );
    assert.ok(state.authenticated);
    const { messages, model, stream } = state.lastChat;
    assert.equal(model, "loopback");
    assert.equal(stream, true);
    assert.deepEqual(messages, [
      { role: "system", content: "Reply with OK." },
      { role: "user", content: "Connection check" },
    ]);
    assert.deepEqual(await otherRows(), denied);
  }
  for (const [failure, label] of cases) {
    await probe(failure, label);
    await probe();
  }
  await wait(() => state.cancelled, "timed-out request cancellation");
  await noPractice();
  assert.equal(events("provider.result").length, cases.length * 2);
  assert.equal(sent.length, cases.length * 2);
  assert.ok(
    sent.every((e) => e.type === "provider.check" && e.data.kind === "llm"),
  );
  assert.equal(await transcript.innerText(), "（暂无对话）");
  console.log(
    "PASS",
    mode,
    "fixed prompt, 401, 429, 404, blank, timeout, one-click retries, redaction",
  );

  assert.deepEqual(await reconnect(), first);
  await probe();
}

async function verifyPractice({ p, mode, state, history, detail }, wire) {
  const { input, transcript, events, sent, confirmStart, safe } = wire;
  const beforePractice = state.paths.length;
  await confirmStart();
  await visible(p.getByTestId("opening"), "首题已就绪");
  assert.ok(await input.isEnabled());
  assert.ok(await button(p, "开启麦克风").isDisabled());
  const id = await p
    .getByTestId("active-practice")
    .getAttribute("data-session");
  const question = state.openings[0].content;
  const text = "我先复现问题，再补回归测试。";
  const followup = `追问 ${text}`;
  state.holdReply = { ...gate(), text: followup };
  await input.fill(text);
  await click(p, "发送");
  await visible(transcript, followup);
  assert.equal(
    sent.find((e) => e.type === "session.start").data.opening_mode,
    "text",
  );
  assert.deepEqual(
    sent.filter((e) => e.type === "chat.send").map((e) => e.data),
    [{ text, text_only: true }],
  );
  const accepted = events("chat.accepted");
  const deltas = events("llm.delta");
  assert.equal(accepted.length, 1);
  assert.equal(accepted[0].text, text);
  assert.equal(accepted[0].session_id, id);
  assert.equal(deltas.map((e) => e.text).join(""), followup);
  assert.ok(
    deltas.every(
      (e) => e.reply_id === accepted[0].reply_id && e.session_id === id,
    ),
  );
  assert.equal(events("llm.done").length, 0);
  state.holdReply.release();
  await wait(() => events("llm.done").length === 1, "stream completion");
  await click(p, "结束会话");
  await wait(() => state.scores.length === 1, "text-only evaluation");
  const turns = [question, text, followup];
  assert.deepEqual(state.scores[0].turns, turns);
  state.scores[0].release({ overall: 87, dimensions: [] });
  await visible(p.getByTestId("current-score"), "总分：87.0");
  await p.reload();
  await visible(p, "双工通道已连接");
  assert.deepEqual(
    (await history()).map((s) => s.session_id),
    [id],
  );
  assert.deepEqual(
    (await detail(id)).messages.map((m) => m.text),
    turns,
  );
  await p.locator(`button.history-item[title="会话 ${id}"]`).click();
  const selected = p.getByTestId("history-detail");
  await click(selected, "完整原文");
  // Only the transcript rows count. The collapsed question editor also
  // contains a copy of each interviewer message for selecting a span.
  const original = selected.locator(".history-messages > li > p");
  await original.first().waitFor();
  assert.deepEqual(await original.allInnerTexts(), turns);
  await click(p, "关闭历史详情");
  // Opening, follow-up, evaluation.
  assert.deepEqual(state.paths.slice(beforePractice), [chat, chat, chat]);
  await safe();
  console.log(
    "PASS",
    mode,
    "denied mic + blocked playback, confirmed start, live follow-up, one history entry, no audio",
  );
}

async function verifyFailures({ p, mode, state, detail, history }, wire) {
  const { llm, start, input, transcript, otherRows, safe, reconnect } = wire;
  // Make the two speech checks green so an accidental reset is observable.
  await check(p, "llm");
  const address = await p
    .getByTestId("config-llm")
    .getByLabel("Base URL")
    .inputValue();
  for (const key of ["asr", "tts"]) {
    const block = p.getByTestId(`config-${key}`);
    await block.locator("summary").click();
    await block.getByLabel("Base URL").fill(address);
  }
  const beforeSave = state.paths.length;
  await save(p);
  await pending(p);
  assert.equal(state.paths.length, beforeSave);
  await denyDevices(p);
  for (const key of models) await check(p, key);
  const checked = await otherRows();
  const beforeFailure = state.paths.length;
  state.failure = 401;
  await start.click();
  await visible(p.getByTestId("opening"), "认证未通过");
  await expectFailure(llm, "认证未通过");
  const id = await p
    .getByTestId("active-practice")
    .getAttribute("data-session");
  assert.deepEqual(await otherRows(), checked);
  assert.ok(await input.isDisabled());
  await safe();
  state.failure = undefined;
  await check(p, "llm");
  await click(p, "重试开场");
  await visible(p.getByTestId("opening"), "首题已就绪");
  assert.equal(
    await p.getByTestId("active-practice").getAttribute("data-session"),
    id,
  );
  const secondQuestion = state.openings.at(-1).content;
  state.failure = 404;
  await input.fill("只保存这条回答");
  await click(p, "发送");
  await expectFailure(llm, "未找到服务或模型");
  assert.deepEqual(await otherRows(), checked);
  assert.equal(await p.getByTestId("audio-error").count(), 0);
  await safe();
  state.failure = undefined;
  await check(p, "llm");
  state.failure = "blank";
  await input.fill("再补一条回答");
  await click(p, "发送");
  await expectFailure(llm, "未收到回复");
  assert.deepEqual(await otherRows(), checked);
  const saved = [secondQuestion, "只保存这条回答", "再补一条回答"];
  assert.deepEqual(
    await transcript.locator(".turn-text").allInnerTexts(),
    saved,
  );
  state.failure = undefined;
  await click(p, "结束会话");
  await wait(() => state.scores.length === 2, "failed reply evaluation");
  assert.deepEqual(state.scores[1].turns, saved);
  state.scores[1].release({ overall: 81, dimensions: [] });
  await visible(p.getByTestId("current-score"), "总分：81.0");
  assert.deepEqual(
    (await detail(id)).messages.map((m) => m.text),
    saved,
  );
  assert.ok(await start.isDisabled());
  assert.equal((await history()).length, 2);
  assert.ok(state.paths.slice(beforeFailure).every((path) => path === chat));
  await check(p, "llm");
  assert.deepEqual(await otherRows(), checked);
  await reconnect();
  for (const key of models) await check(p, key);
  const beforeResave = state.paths.length;
  await save(p);
  await pending(p);
  assert.equal(state.paths.length, beforeResave);
  await safe();
  console.log(
    "PASS",
    mode,
    "live opening and follow-up failures isolated to chat, save and reconnect reset checks",
  );
}

runBrowser({
  provider: textProvider,
  devices: simulatedDevices,
  prepare,
  async run(fixture) {
    const wire = await observe(fixture.p, fixture.state);
    await verifyChecks(fixture, wire);
    await verifyPractice(fixture, wire);
    await verifyFailures(fixture, wire);
  },
}).catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
