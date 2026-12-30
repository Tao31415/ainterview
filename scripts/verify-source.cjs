// Run from a source checkout on macOS. No installed app or model credentials.
const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const { once } = require("node:events");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { chromium } = require("playwright");
const {
  button,
  click,
  port,
  prepare,
  visible,
  wait,
} = require("./browser-fixture.cjs");
const { provider, simulatedDevices } = require("./verify-m1.cjs");

const host = "127.0.0.1";

function signalProcess(pid, signal) {
  try {
    process.kill(pid, signal);
    return true;
  } catch (error) {
    if (error.code === "ESRCH") return false;
    throw error;
  }
}

async function healthy(url) {
  try {
    const res = await fetch(`${url}/healthz`, {
      signal: AbortSignal.timeout(1000),
    });
    return res.ok && (await res.text()) === "ok";
  } catch {
    return false;
  }
}

async function dev(env) {
  let listen = await port();
  while (`${host}:${listen}` === env.CORE_ADDR) listen = await port();
  const url = `http://${host}:${listen}`;
  const child = spawn(
    "pnpm",
    ["dev", "--host", host, "--port", String(listen), "--strictPort"],
    {
      cwd: path.join(__dirname, "../ui"),
      env,
      detached: true,
      stdio: ["ignore", "pipe", "ignore"],
    },
  );
  const exit = once(child, "exit");
  let output = "";
  child.stdout.on("data", (b) => {
    output = (output + b).slice(-4096);
  });
  return {
    url,
    async ready(expected) {
      await wait(async () => {
        assert.equal(child.exitCode, null, "pnpm dev exited early");
        return (
          output.includes(`[ensure-core] Core ${expected}`) &&
          (await healthy(url))
        );
      }, `pnpm dev: ${expected}`);
    },
    async stop() {
      if (child.exitCode === null && !child.signalCode) {
        signalProcess(-child.pid, "SIGTERM");
        await exit;
      }
    },
  };
}

// Hold a stand-in before it can listen. Terminating Vite while ensureCore is
// pending must also stop its child, even when go run would still be compiling.
async function interruptStartup(env, scratch) {
  const bin = path.join(scratch, "delayed-core");
  const marker = path.join(scratch, "pending.pid");
  fs.writeFileSync(
    bin,
    '#!/bin/sh\necho $$ > "$CORE_DATA_DIR/pending.pid"\nexec /bin/sleep 60\n',
    { mode: 0o700 },
  );
  const server = await dev({ ...env, CORE_BIN: bin, CORE_DATA_DIR: scratch });
  let pid;
  try {
    await wait(
      () => fs.existsSync(marker) && fs.statSync(marker).size > 0,
      "pending Core",
    );
    pid = Number(fs.readFileSync(marker, "utf8"));
    assert.ok(Number.isSafeInteger(pid) && pid > 1);
    await server.stop();
    await wait(() => !signalProcess(pid, 0), "pending Core shutdown");
    pid = undefined;
  } finally {
    await server.stop();
    if (pid > 1) signalProcess(pid, "SIGTERM");
  }
}

async function exercise(browser, scratch) {
  const addr = `${host}:${await port()}`;
  const env = {
    HOME: process.env.HOME,
    PATH: process.env.PATH,
    TMPDIR: os.tmpdir(),
    GOPATH: process.env.GOPATH,
    GOMODCACHE: process.env.GOMODCACHE,
    GOCACHE: process.env.GOCACHE,
    CORE_ADDR: addr,
    CORE_CONFIG: path.join(scratch, "config.yaml"),
    CORE_DATA_DIR: path.join(scratch, "data"),
  };
  await interruptStartup(env, scratch);
  const target = `http://${addr}`;
  const service = provider();
  const ctx = await browser.newContext();
  await ctx.addInitScript(simulatedDevices);
  ctx.setDefaultTimeout(10000);
  const errors = [];
  ctx.on("page", (p) =>
    p.on("pageerror", (error) => errors.push(error.message)),
  );
  // Confirm routing before submitting any changes through the proxy.
  const model = path.basename(scratch);
  fs.writeFileSync(env.CORE_CONFIG, `llm:\n  model: ${model}\n`, {
    mode: 0o600,
  });
  const owner = await dev(env);
  try {
    service.server.listen(0, host);
    await once(service.server, "listening");
    await owner.ready("started");
    const config = await (await fetch(`${owner.url}/config`)).json();
    assert.ok(config.llm.model === model, "Vite routed to the wrong Core");
    const first = await ctx.newPage();
    await first.goto(owner.url);
    await visible(first, "双工通道已连接");
    await prepare(first, `http://${host}:${service.server.address().port}/v1`);
    await click(first, "开始会话");
    await visible(first.getByTestId("transcript"), "首题 1 · 甲");
    const session = await first
      .getByTestId("active-practice")
      .getAttribute("data-session");
    assert.ok(session);
    const guest = await dev({ ...env, CORE_TARGET: target });
    try {
      await guest.ready("already running");
      const second = await ctx.newPage();
      await second.goto(guest.url);
      await visible(second, "进行中 · 只读");
      assert.equal(
        await second
          .getByTestId("active-practice")
          .getAttribute("data-session"),
        session,
      );
      assert.ok(await button(second, "结束会话").isDisabled());
      assert.equal(
        await second
          .getByTestId("config-llm")
          .getByLabel("Model", { exact: true })
          .inputValue(),
        "original",
      );
      await second.close();
    } finally {
      await guest.stop();
    }
    assert.ok(await healthy(target));
    await first.getByPlaceholder("输入消息…").fill("本地源码练习");
    await click(first, "发送");
    await visible(first.getByTestId("transcript"), "追问 本地源码练习");
    await click(first, "结束会话");
    await wait(() => service.state.scores.length === 1, "one evaluation");
    service.state.scores[0].release({
      overall: 87,
      dimensions: [{ name: "depth", score: 87 }],
    });
    await visible(first.getByTestId("current-score"), "总分：87.0");
    const history = await (await fetch(`${target}/sessions`)).json();
    assert.deepEqual(
      history.map((s) => [s.session_id, s.overall]),
      [[session, 87]],
    );
    assert.equal(service.state.openings.length, 1);
    assert.ok(fs.readFileSync(env.CORE_CONFIG, "utf8").includes("original"));
    assert.ok(fs.existsSync(path.join(env.CORE_DATA_DIR, "ainterview.db")));
    assert.deepEqual(errors, []);
  } finally {
    service.cleanup();
    service.server.closeAllConnections();
    service.server.close();
    await ctx.close();
    await owner.stop();
    await wait(async () => !(await healthy(target)), "owned Core shutdown");
  }
  console.log(
    "PASS source: interrupted startup, pnpm dev, go run, configuration, second Vite reuses Core, same session, score and shutdown",
  );
}

async function main() {
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM_BIN,
    args: ["--mute-audio"],
  });
  const scratch = fs.mkdtempSync(path.join(os.tmpdir(), "ainterview-source-"));
  try {
    await exercise(browser, scratch);
  } finally {
    await browser.close();
    fs.rmSync(scratch, { recursive: true, force: true });
  }
}
main().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
