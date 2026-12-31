// #54: run from the repository root. Real Core, Vite, and Chromium, with
// loopback speech endpoints and no microphone or paid provider access.
const assert = require("node:assert/strict");
const http = require("node:http");
const {
  runBrowser,
  button,
  click,
  visible,
  wait,
} = require("./browser-fixture.cjs");
const { simulatedDevices } = require("./verify-m1.cjs");

const kinds = ["asr", "tts"];
const row = (p, kind) => p.getByTestId(`check-${kind}`);
const form = (p, kind) => p.getByTestId(`config-${kind}`);
const marker = "synthetic-credential-marker";
const diagnostic = "synthetic-provider-diagnostic";
const secretFree = (text) =>
  assert.ok(
    !text.includes(marker) && !text.includes(diagnostic),
    "provider data leaked",
  );

async function checkSample(req, body, kind) {
  assert.equal(req.method, "POST");
  assert.ok(
    req.headers.authorization === `Bearer ${kind}-${marker}`,
    "wrong saved credential",
  );
  if (kind === "tts") {
    const { input, model, voice, response_format } = JSON.parse(body);
    assert.deepEqual(
      [input, model, voice, response_format],
      ["你好", "saved-tts", "local", "pcm"],
    );
    return;
  }
  const fields = await new Response(body, {
    headers: { "Content-Type": req.headers["content-type"] },
  }).formData();
  assert.equal(fields.get("model"), "saved-asr");
  const wav = Buffer.from(await fields.get("file").arrayBuffer());
  assert.equal(wav.toString("ascii", 0, 4), "RIFF");
  assert.equal(wav.toString("ascii", 8, 16), "WAVEfmt ");
  assert.equal(wav.readUInt16LE(20), 1);
  assert.equal(wav.readUInt16LE(22), 1);
  assert.equal(wav.readUInt32LE(24), 16000);
  assert.equal(wav.readUInt16LE(34), 16);
  assert.equal(wav.toString("ascii", 36, 40), "data");
  assert.equal(wav.readUInt32LE(40), 32000);
  assert.equal(wav.length, 32044);
  assert.ok(
    wav.subarray(44).every((byte) => byte === 0),
    "not silent",
  );
}

function provider() {
  const state = { calls: { asr: [], tts: [] }, response: {}, unexpected: 0 };
  const server = http.createServer(async (req, res) => {
    const kind = {
      "/v1/audio/transcriptions": "asr",
      "/v1/audio/speech": "tts",
    }[req.url];
    if (!kind) {
      state.unexpected++;
      return res.writeHead(404).end();
    }
    const call = { start: Date.now() };
    state.calls[kind].push(call);
    const reply = state.response[kind];
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    try {
      await checkSample(req, Buffer.concat(chunks), kind);
    } catch (error) {
      state.error ??= error;
      return res.writeHead(400).end();
    }
    if (reply === "hang") {
      res.on("close", () => {
        call.cancelled = Date.now();
      });
      call.pending = true;
      return;
    }
    if (typeof reply === "number") {
      return res
        .writeHead(reply, { "Content-Type": "application/json" })
        .end(JSON.stringify({ error: { message: diagnostic + marker } }));
    }
    if (reply)
      return res.writeHead(200, { "Content-Type": reply[0] }).end(reply[1]);
    if (kind === "asr")
      return res
        .writeHead(200, { "Content-Type": "application/json" })
        .end('{"text":""}');
    res
      .writeHead(200, { "Content-Type": "audio/pcm; rate=24000" })
      .end(Buffer.from([0, 1, 2, 3]));
  });
  server.on("connect", (_req, socket) => {
    state.unexpected++;
    socket.destroy();
  });
  return { server, state };
}

async function prepare(p, url) {
  await visible(p, "双工通道已连接");
  await visible(p, "可能产生费用");
  for (const kind of kinds) {
    const block = form(p, kind);
    await block.locator("summary").click();
    await block.getByLabel("Base URL").fill(url);
    await block.getByLabel("Model", { exact: true }).fill(`saved-${kind}`);
    await block.getByLabel("API Key").fill(`${kind}-${marker}`);
    if (kind === "tts") await block.getByLabel("Voice").fill("local");
  }
}

async function verify({ p, mode, state, history }) {
  const incoming = [];
  const outgoing = [];
  p.on("websocket", (socket) => {
    if (new URL(socket.url()).pathname !== "/ws") return;
    for (const [event, frames] of [
      ["framesent", outgoing],
      ["framereceived", incoming],
    ]) {
      socket.on(event, ({ payload }) =>
        frames.push(
          typeof payload === "string"
            ? JSON.parse(payload)
            : { type: "binary" },
        ),
      );
    }
  });
  const events = (type) =>
    incoming.filter((e) => e.type === type).map((e) => e.data);
  const calls = (kind) => state.calls[kind].length;
  const total = () => calls("asr") + calls("tts");
  async function safe() {
    if (state.error) throw state.error;
    assert.equal(state.unexpected, 0);
    secretFree(
      JSON.stringify([incoming, outgoing]) +
        (await p.locator("body").innerText()),
    );
    assert.ok(
      await p.evaluate(
        () =>
          !window.lastPacket &&
          !window.audioEvents.length &&
          !window.liveSources.size &&
          !window.tracks.length,
      ),
    );
  }

  async function connected(snapshotCount) {
    await visible(p, "双工通道已连接");
    await wait(
      () => events("session.snapshot").length === snapshotCount,
      "idle snapshot",
    );
    for (const kind of ["llm", ...kinds, "mic", "playback"])
      await visible(row(p, kind), "待检查");
    assert.ok(await button(p, "开始会话").isDisabled());
  }

  // Save triggers a reload. Capture the response before Chromium discards it.
  let saved;
  await p.route("**/config", async (route) => {
    if (route.request().method() !== "PUT") return route.continue();
    const response = await route.fetch();
    saved = await response.text();
    await route.fulfill({ response });
  });
  await Promise.all([p.waitForEvent("load"), click(p, "保存配置")]);
  await p.unroute("**/config");
  secretFree(saved);
  await connected(1);
  const first = events("session.snapshot")[0];
  assert.equal(first.status, "idle");
  assert.equal(first.session_id, "");
  assert.deepEqual(first.messages, []);
  assert.deepEqual(await history(), []);
  const score = () => p.request.get(new URL("/score", p.url()).href);
  assert.equal((await score()).status(), 404);
  secretFree(
    await (await p.request.get(new URL("/config", p.url()).href)).text(),
  );
  for (const kind of kinds) {
    const block = form(p, kind);
    await block.locator("summary").click();
    const url = block.getByLabel("Base URL");
    await url.fill(`${await url.inputValue()}/unsaved`);
    await block.getByLabel("Model", { exact: true }).fill("unsaved");
    assert.equal(await block.getByLabel("API Key").inputValue(), "");
  }
  await visible(p, "可能产生费用");
  assert.equal(total(), 0);
  assert.equal(outgoing.length, 0);

  async function probe(kind, reply, error) {
    const count = total();
    const results = events("provider.result").length;
    const otherRows = () =>
      Promise.all(
        ["llm", "mic", "playback", ...kinds]
          .filter((k) => k !== kind)
          .map((k) => row(p, k).innerText()),
      );
    const before = await otherRows();
    state.response[kind] = reply;
    const target = row(p, kind);
    await target.getByRole("button").click();
    // A recheck may have the same outcome as the previous probe.
    await wait(
      () => events("provider.result").length > results,
      `fresh ${kind} result`,
    );
    if (error) {
      await visible(target, error);
      await visible(target, "未通过");
      assert.ok(await target.getByRole("button").isEnabled());
    } else await visible(target, "可用");
    await safe();
    assert.equal(total(), count + 1, "expected one call per action");
    assert.deepEqual(await otherRows(), before);
    const result = events("provider.result").at(-1);
    assert.equal(result.kind, kind);
    assert.equal(result.ok, !error);
    assert.deepEqual(outgoing.at(-1), {
      type: "provider.check",
      data: { kind },
    });
  }

  for (const kind of kinds) {
    await probe(kind);
    for (const [status, label] of [
      [401, "认证未通过"],
      [429, "服务额度不足"],
      [404, "未找到服务或模型"],
    ]) {
      await probe(kind, status, label);
      await probe(kind);
    }
  }
  await probe("asr", ["application/json", "{}"], "响应格式");
  await probe("asr");
  for (const [type, body] of [
    ["audio/pcm", ""],
    ["audio/pcm", "abc"],
    ["audio/mpeg", "ID3a"],
    ["audio/wav", "RIFFabcdWAVE"],
    ["text/html", "<html>"],
    ["application/json", "{}"],
  ]) {
    await probe("tts", [type, body], "有效的 PCM");
  }
  await probe("tts");
  console.log(
    "PASS",
    mode,
    "saved configuration, silent WAV, empty transcript, fixed phrase and raw PCM validation",
  );
  console.log(
    "PASS",
    mode,
    "401/429/404, one request per click, isolated retries and redaction",
  );

  async function hang(kind) {
    const target = row(p, kind);
    const before = calls(kind);
    state.response[kind] = "hang";
    await target.getByRole("button").click();
    await visible(target, "检查中");
    assert.ok(await target.getByRole("button").isDisabled());
    await wait(
      () => state.calls[kind][before]?.pending,
      "held provider request",
    );
    // Bypass the disabled button to exercise deduplication in Core.
    await p.evaluate((kind) => {
      window.duplex.send(
        JSON.stringify({ type: "provider.check", data: { kind } }),
      );
    }, kind);
    const other = kind === "asr" ? "tts" : "asr";
    await probe(other);
    assert.equal(calls(kind), before + 1);
    return state.calls[kind][before];
  }

  for (const kind of kinds) {
    const pending = await hang(kind);
    const count = total();
    await row(p, kind)
      .getByRole("alert")
      .filter({ hasText: "请求超时" })
      .waitFor({ timeout: 15000 });
    await wait(() => pending.cancelled, "cancellation on timeout");
    const elapsed = pending.cancelled - pending.start;
    assert.ok(elapsed >= 9000 && elapsed < 15000, `timeout after ${elapsed}ms`);
    assert.equal(total(), count);
    await safe();
    await probe(kind);
    console.log(
      "PASS",
      mode,
      kind,
      "deduplication, independent check, timeout and retry",
      elapsed,
      "ms",
    );
  }

  for (const kind of kinds) {
    const pending = await hang(kind);
    const count = total();
    const results = events("provider.result").length;
    const snapshots = events("session.snapshot").length;
    await p.evaluate(() => window.duplex.close());
    await visible(p, "重连中");
    await wait(() => pending.cancelled, "cancel on disconnect");
    assert.ok(
      pending.cancelled - pending.start < 9000,
      "request only stopped at timeout",
    );
    await connected(snapshots + 1);
    assert.equal(total(), count);
    assert.equal(events("provider.result").length, results);
    await probe(kind);
  }
  assert.ok(
    outgoing.every(
      (e) => e.type === "provider.check" && kinds.includes(e.data.kind),
    ),
  );
  assert.ok(
    incoming.every((e) =>
      ["hello", "session.snapshot", "provider.result"].includes(e.type),
    ),
  );
  assert.equal(outgoing.length, total() + 4); // Four duplicates sent on purpose.
  assert.equal(events("provider.result").length, total() - 2); // Two disconnects.
  for (const snapshot of events("session.snapshot"))
    assert.deepEqual(snapshot, first);
  assert.deepEqual(await history(), []);
  assert.equal((await score()).status(), 404);
  assert.equal(await p.getByTestId("transcript").innerText(), "（暂无对话）");
  await safe();
  console.log(
    "PASS",
    mode,
    "disconnect cancels either category, snapshots unchanged, no playback, history or scoring",
  );
}

runBrowser({ provider, devices: simulatedDevices, prepare, run: verify }).catch(
  (err) => {
    console.error(err);
    process.exitCode = 1;
  },
);
