const assert = require("node:assert/strict");
const { spawn, execFileSync } = require("node:child_process");
const { once } = require("node:events");
const fs = require("node:fs");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const { chromium } = require("playwright");

const project = path.resolve(__dirname, "..");

const host = "127.0.0.1";
async function port() {
  const temp = http.createServer().listen(0, host);
  await once(temp, "listening");
  const value = temp.address().port;
  await new Promise((resolve) => temp.close(resolve));
  return value;
}
async function wait(test, what) {
  const until = Date.now() + 12000;
  while (!(await test())) {
    if (Date.now() > until) throw Error(`Timed out waiting for ${what}`);
    await new Promise((r) => setTimeout(r, 30));
  }
}
const button = (p, name) => p.getByRole("button", { name, exact: true });
const click = (p, name) => button(p, name).click();
const visible = (p, text) =>
  p.getByText(text, { exact: false }).first().waitFor({ state: "visible" });
async function check(p, kind) {
  const row = p.getByTestId(`check-${kind}`);
  if (!(await row.innerText()).includes("可用"))
    await row.getByRole("button").click();
  await visible(row, "可用");
}
async function savePractice(p, method, status = method === "PUT" ? 200 : 201) {
  const [response] = await Promise.all([
    p.waitForResponse(
      (r) =>
        r.request().method() === method &&
        r.url().includes("/practice-configs"),
    ),
    click(p, "保存练习配置"),
  ]);
  assert.equal(response.status(), status);
  await button(p, "保存练习配置").waitFor();
  if (response.ok()) return response.json();
}

async function rerunOpening(p) {
  await click(p, "重跑评分");
  const dialog = p.getByRole("dialog");
  await dialog.getByLabel("本次评分标准").selectOption("opening");
  await click(dialog, "确认重跑");
}

async function prepare(p, url, playback = "whole") {
  await p.getByTestId("config").waitFor();
  for (const key of ["llm", "asr", "tts"]) {
    const block = p.getByTestId(`config-${key}`);
    if (key !== "llm") await block.locator("summary").click();
    const address = block.getByLabel("Base URL");
    assert.equal(await address.inputValue(), "");
    await address.fill(url);
    await block.getByLabel("Model", { exact: true }).fill("original");
    if (key === "tts") await block.getByLabel("Voice").fill("local");
  }
  const selector = p.getByLabel("回复播报方式");
  assert.equal(await selector.inputValue(), "whole");
  if (playback !== "whole") await selector.selectOption(playback);
  const panel = p.getByTestId("practice-config");
  await panel.getByLabel("当前练习配置").waitFor();
  await panel.getByLabel("配置名称").fill("甲");
  await panel.getByLabel("面试官角色").fill("original interviewer");
  await click(panel, "添加练习评分维度");
  await panel.getByPlaceholder("维度名").fill("depth");
  await panel.getByPlaceholder("评分标准").fill("original criteria");
  await panel.getByLabel("题目库").fill("original question");
  await savePractice(p, "PUT");
  await Promise.all([p.waitForEvent("load"), click(p, "保存配置")]);
  await visible(p, "双工通道已连接");
  await check(p, "llm");
  await click(p, "检查麦克风");
  await visible(p, "麦克风权限被拒绝");
}
async function stop(child) {
  if (child?.exitCode === null && !child.signalCode) {
    child.kill("SIGTERM");
    await once(child, "exit");
  }
}

async function exercise(browser, scratch, mode, suite) {
  const { server, state, cleanup } = suite.provider();
  server.listen(0, host);
  await once(server, "listening");
  const addr = `${host}:${await port()}`;
  const backend = `http://${addr}`;
  let uiPort = await port();
  while (addr === `${host}:${uiPort}`) uiPort = await port();
  const pageURL = new URL(`http://${host}:${uiPort}/`);
  if (!suite.autoAudio) pageURL.searchParams.set("audio", mode);
  if (suite.duplex === false) pageURL.searchParams.set("duplex", "0");
  const url = pageURL.href;
  const providerURL = `http://${host}:${server.address().port}/v1`;
  const dir = path.join(scratch, mode);
  fs.mkdirSync(dir);
  suite.seed?.(dir, providerURL);
  const configPath = path.join(dir, suite.configDir ?? "", "config.yaml");
  const env = {
    HOME: suite.loopback ? scratch : process.env.HOME,
    PATH: process.env.PATH,
    TMPDIR: os.tmpdir(),
    // Trap accidental requests to unconfigured adapters' HTTPS defaults.
    // Go connects to loopback providers directly.
    HTTPS_PROXY: `http://${host}:${server.address().port}`,
    ...(suite.loopback && {
      BASELINE_PROVIDER: new URL(providerURL).host,
    }),
    CORE_ADDR: addr,
    CORE_TARGET: backend,
    CORE_CONFIG: configPath,
    CORE_DATA_DIR: dir,
  };
  const ctx = await browser.newContext({
    viewport: { width: 1200, height: 900 },
  });
  const errors = [];
  ctx.on("page", (page) => page.on("pageerror", (e) => errors.push(e.message)));
  ctx.setDefaultTimeout(9000);
  if (suite.autoAudio && mode === "pcm") {
    await ctx.addInitScript(() => {
      for (const name of [
        "AudioEncoder",
        "AudioDecoder",
        "AudioData",
        "EncodedAudioChunk",
      ])
        Reflect.deleteProperty(window, name);
    });
  }
  await ctx.addInitScript(suite.devices);
  const p = await ctx.newPage();
  suite.observe?.(p, state);

  const history = () => fetch(`${backend}/sessions`).then((r) => r.json());
  const detail = (id) =>
    fetch(`${backend}/sessions/${id}`).then((r) => r.json());
  let core;
  let vite;
  const startCore = () => {
    core = spawn(`${scratch}/core`, [], {
      env,
      stdio: [
        suite.loopback ? "pipe" : "ignore",
        suite.mark ? "pipe" : "ignore",
        "ignore",
      ],
    });
    if (suite.loopback) state.sync = () => core.stdin.write("sync\n");
    if (suite.mark) {
      require("node:readline")
        .createInterface({ input: core.stdout })
        .on("line", (line) => suite.mark(state, line));
    }
  };
  try {
    startCore();
    await wait(
      () =>
        fetch(`${backend}/healthz`)
          .then((x) => x.ok)
          .catch(() => false),
      "Core",
    );
    vite = spawn(
      `${project}/ui/node_modules/.bin/vite`,
      ["--host", host, "--port", String(uiPort), "--strictPort"],
      { cwd: `${project}/ui`, env, stdio: "ignore" },
    );
    await wait(
      () =>
        fetch(url)
          .then((x) => x.ok)
          .catch(() => false),
      "Vite",
    );
    await p.goto(url);
    await visible(
      p.getByTestId("audio-format"),
      mode === "pcm" ? "PCM" : "Opus",
    );
    await (suite.prepare ?? prepare)(p, providerURL, suite.playback);
    const restart = async (onStop) => {
      await stop(core);
      await onStop?.();
      await visible(p, "重连中");
      startCore();
      await visible(p, "双工通道已连接");
    };
    await suite.run({
      p,
      mode,
      state,
      history,
      detail,
      restart,
      url,
      dataDir: dir,
      configPath,
      version: browser.version(),
    });
    assert.deepEqual(errors, []);
  } finally {
    cleanup?.();
    await ctx.close();
    await stop(vite);
    await stop(core);
    server.closeAllConnections();
    server.close();
  }
}

async function runBrowser(suite) {
  const scratch = fs.mkdtempSync(path.join(os.tmpdir(), "ainterview-browser-"));
  try {
    execFileSync(
      "go",
      [
        "build",
        ...(suite.mark
          ? [suite.loopback ? "-tags=baseline,loopback" : "-tags=baseline"]
          : []),
        "-o",
        `${scratch}/core`,
        "./cmd/core",
      ],
      {
        cwd: `${project}/core`,
      },
    );
    const browser = await chromium.launch({
      executablePath: process.env.CHROMIUM_BIN,
      args: ["--autoplay-policy=no-user-gesture-required", "--mute-audio"],
    });
    try {
      console.log("Chromium", browser.version());
      for (const mode of ["opus", "pcm"])
        await exercise(browser, scratch, mode, suite);
    } finally {
      await browser.close();
    }
  } finally {
    fs.rmSync(scratch, { recursive: true, force: true });
  }
}
module.exports = {
  port,
  prepare,
  runBrowser,
  rerunOpening,
  wait,
  button,
  click,
  visible,
  check,
  savePractice,
};
