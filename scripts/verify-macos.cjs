// Exercise the distributed executable, never go run, Vite or the developer's profile.
const assert = require("node:assert/strict");
const { spawn, execFileSync } = require("node:child_process");
const { once } = require("node:events");
const fs = require("node:fs");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const { chromium } = require("playwright");
const {
  button,
  check,
  click,
  port,
  prepare,
  visible,
  wait,
} = require("./browser-fixture.cjs");
const { provider, simulatedDevices } = require("./verify-m1.cjs");

const practice = require("./macos-practice.cjs");
const upgrade = require("./macos-upgrade.cjs");

async function verify(mode, browser, binary, home, scenario, previous) {
  const service = provider({ detailedScores: Boolean(scenario) });
  const host = "127.0.0.1";
  const number = await port();
  const url = `http://${host}:${number}/`;
  const address = `${url}?audio=${mode}`;
  const children = [];
  const ctx = await browser.newContext();
  await ctx.addInitScript(simulatedDevices);
  ctx.setDefaultTimeout(10000);
  const errors = [];
  ctx.on("page", (p) =>
    p.on("pageerror", (error) => errors.push(error.message)),
  );
  // The app has no access to a development PATH, config overrides or provider credentials.
  function launch(executable = binary) {
    const child = spawn(
      executable,
      ["--no-browser", "--port", String(number)],
      {
        cwd: home,
        env: { HOME: home, PATH: "/nonexistent" },
        stdio: ["ignore", "pipe", "pipe"],
      },
    );
    const run = { child, out: "", error: "", exit: once(child, "exit") };
    child.stdout.on("data", (s) => {
      run.out += s;
    });
    child.stderr.on("data", (s) => {
      run.error += s;
    });
    children.push(run);
    return run;
  }
  async function stop({ child, exit }) {
    if (child.exitCode === null && !child.signalCode) child.kill("SIGTERM");
    await exit;
  }
  const ready = async (run) => {
    await wait(
      () => run.out.includes(url) || run.child.exitCode !== null,
      "installed Core",
    );
    assert.ok(run.out.includes(url), run.error);
  };
  const exitCode = async (run, code) => {
    await wait(() => run.child.exitCode !== null, "launcher exit");
    assert.equal(run.child.exitCode, code, run.error);
  };
  const conflict = http.createServer((_, res) => res.end("ok"));
  try {
    if (scenario) {
      service.server.listen(0, host);
      await once(service.server, "listening");
      await scenario({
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
      });
      assert.deepEqual(errors, []);
      return;
    }
    conflict.listen(number, host);
    await once(conflict, "listening");
    const rejected = launch();
    await exitCode(rejected, 1);
    assert.match(rejected.error, /端口/);
    assert.equal(rejected.out, "");
    assert.equal(
      fs.existsSync(path.join(home, "Library/Application Support/ainterview")),
      false,
    );
    await new Promise((resolve) => conflict.close(resolve));

    service.server.listen(0, host);
    await once(service.server, "listening");
    const launches = [launch(), launch()];
    await Promise.all(launches.map(ready));
    await wait(
      () => launches.some((r) => r.child.exitCode === 0),
      "second instance reused Core",
    );
    const owners = launches.filter((r) => r.child.exitCode === null);
    assert.equal(owners.length, 1);
    const page = await ctx.newPage();
    await page.goto(address);
    await visible(
      page.getByTestId("audio-format"),
      mode === "pcm" ? "PCM" : "Opus",
    );
    await visible(page, "先设置对话生成");
    await page.setViewportSize({ width: 375, height: 812 });
    await page.getByTestId("config-llm").locator("summary").click();
    await click(page, "设置对话模型");
    assert.ok(
      await page.evaluate(
        () =>
          document.activeElement.id === "model-provider" &&
          document.documentElement.scrollWidth <= innerWidth,
      ),
    );
    await page.setViewportSize({ width: 1200, height: 900 });
    await prepare(page, `http://${host}:${service.server.address().port}/v1`);
    assert.equal(await page.getByText("先设置对话生成").count(), 0);
    assert.deepEqual(await (await fetch(`${url}sessions`)).json(), []);
    await page.evaluate(() => {
      window.allowed = true;
    });
    for (const kind of ["mic", "playback", "asr", "tts"])
      await check(page, kind);
    await click(page, "开始会话");
    await visible(page.getByTestId("opening"), "首题播报完成");
    const id = await page
      .getByTestId("active-practice")
      .getAttribute("data-session");
    const again = launch();
    await exitCode(again, 0);
    await ready(again);
    const observer = await ctx.newPage();
    await observer.goto(address);
    await visible(observer, "进行中 · 只读");
    assert.ok(await button(observer, "结束会话").isDisabled());
    assert.ok(await button(observer, "发送").isDisabled());
    await visible(page, "进行中 · 控制页");
    assert.equal(
      await observer
        .getByTestId("active-practice")
        .getAttribute("data-session"),
      id,
    );
    assert.equal(owners[0].child.exitCode, null);

    const answer = "离线练习回答";
    service.state.recognition = {
      promise: Promise.resolve(answer),
      release() {},
    };
    await page.evaluate(() => window.markedAnswer(440));
    await visible(page.getByTestId("transcript"), `追问 ${answer}`);
    await click(page, "结束会话");
    await wait(() => service.state.scores.length === 1, "evaluation");
    const score = service.state.scores[0];
    assert.deepEqual(score.turns, ["首题 1 · 甲", answer, `追问 ${answer}`]);
    score.release({ overall: 88, dimensions: [{ name: "depth", score: 88 }] });
    await visible(page.getByTestId("current-score"), "总分：88.0");
    await visible(observer, "总分 88.0");
    await observer.close();
    await page.close();
    await stop(owners[0]);
    const profile = path.join(
      home,
      "Library/Application Support/ainterview/current",
    );
    assert.ok(fs.existsSync(path.join(profile, "ainterview.db")));
    assert.ok(fs.existsSync(path.join(profile, "config.yaml")));
    assert.equal(fs.statSync(profile).mode & 0o077, 0);
    const restarted = launch();
    await ready(restarted);
    const restored = await ctx.newPage();
    await restored.goto(address);
    await visible(restored, "双工通道已连接");
    await visible(restored, "总分 88.0");
    const history = await (await fetch(`${url}sessions`)).json();
    assert.deepEqual(
      history.map((s) => s.session_id),
      [id],
    );
    assert.equal(history[0].overall, 88);
    assert.equal(service.state.openings.length, 1);
    assert.equal(service.state.scores.length, 1);
    assert.deepEqual(errors, []);
    console.log(
      "PASS",
      mode,
      "installed app: conflict, concurrent start, configuration, two pages, audio, score, restart",
    );
  } finally {
    conflict.close();
    service.cleanup();
    service.server.closeAllConnections();
    service.server.close();
    await ctx.close();
    await Promise.all(children.map(stop));
  }
}

async function main() {
  const app = path.resolve(process.argv[2] ?? "dist/AI 面试机.app");
  execFileSync("/usr/bin/codesign", ["--verify", "--strict", app]);
  const previous = process.argv[3] && path.resolve(process.argv[3]);
  if (previous)
    execFileSync("/usr/bin/codesign", ["--verify", "--strict", previous]);
  const version = (bundle) =>
    execFileSync(
      "/usr/bin/plutil",
      [
        "-extract",
        "CFBundleShortVersionString",
        "raw",
        "-o",
        "-",
        path.join(bundle, "Contents/Info.plist"),
      ],
      { encoding: "utf8" },
    ).trim();
  console.log(
    "Installed",
    version(app),
    "previous",
    previous ? version(previous) : "none",
  );
  const scratch = fs.mkdtempSync(path.join(os.tmpdir(), "ainterview-macos-"));
  try {
    const installed = path.join(scratch, "安装目录", "AI 面试机.app");
    fs.cpSync(app, installed, { recursive: true });
    const binary = path.join(installed, "Contents/MacOS/ainterview");
    const browser = await chromium.launch({
      executablePath: process.env.CHROMIUM_BIN,
      args: ["--autoplay-policy=no-user-gesture-required", "--mute-audio"],
    });
    try {
      console.log(
        "macOS",
        execFileSync("sw_vers", ["-productVersion"], {
          encoding: "utf8",
        }).trim(),
        os.arch(),
        "Chromium",
        browser.version(),
      );

      const old = previous && path.join(previous, "Contents/MacOS/ainterview");
      const scenarios = [["fresh"], ["practice", practice]];
      if (old)
        scenarios.push(
          ["upgrade", upgrade, old],
          ["practice-upgrade", practice, old],
        );
      for (const mode of ["opus", "pcm"]) {
        for (const [name, run, from] of scenarios) {
          const home = path.join(scratch, `${mode}-${name}`);
          fs.mkdirSync(home);
          await verify(mode, browser, binary, home, run, from);
        }
      }
    } finally {
      await browser.close();
    }
  } finally {
    fs.rmSync(scratch, { recursive: true, force: true });
  }
}
main().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
