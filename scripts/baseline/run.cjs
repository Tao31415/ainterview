const { check, click, visible, runBrowser } = require("../browser-fixture.cjs");
const { devices, processor } = require("./probe.cjs");
const { samples, provider, mark } = require("./provider.cjs");

async function group(p, state) {
  await check(p, "tts");
  await click(p, "仅文字开始");
  await visible(p.getByTestId("transcript"), "请介绍一个项目");
  await p.evaluate((source) => window.beginSampleGroup(source), processor);
  await click(p, "开启麦克风");
  await visible(p, "关闭麦克风");
  // Wait for the first live microphone frames, not just React's button.
  await p.waitForFunction(() => window.probe.snapshot().uplink >= 10);
  const turns = [];
  for (const sample of samples) {
    const row = {
      sample: sample.name,
      endpoint: [],
      asr: [],
      generated: [],
      requests: [],
    };
    state.row = row;
    turns.push(row);
    Object.assign(row, await p.evaluate((s) => window.probe.emit(s), sample));
    // A second utterance during the old response is the fifth sample.
    // Keep listening past the entire old queue to catch a late resumption.
    try {
      await p.waitForFunction(
        ({ startFrame, sample }) => {
          const { events, spans, frame, rate } = window.probe.snapshot();
          if (sample === "failure")
            return (
              events.some((e) => e.kind === "error") &&
              frame > startFrame + rate * 1.95
            );
          const first = spans[1].find(([a]) => a >= startFrame);
          return (
            first &&
            frame - first[0] > rate * (sample === "interrupt" ? 0.16 : 0.55)
          );
        },
        { startFrame: row.startFrame, sample: row.sample },
        { timeout: 5500 },
      );
    } catch (err) {
      if (err.name !== "TimeoutError") throw err;
      row.timeout = true;
    }
  }
  const observed = await p.evaluate(() => window.probe.snapshot());
  state.row = null;
  await click(p, "结束会话");
  await visible(p, "空闲");
  await p.evaluate(() => window.releaseSampleGroup());
  return { turns, ...observed };
}

async function collect(runs) {
  const channels = [];
  await runBrowser({
    devices,
    provider,
    mark,
    async run({ p, mode, state, version, history }) {
      const config = await p.evaluate(async () =>
        (await fetch("/config")).json(),
      );
      const channel = {
        mode,
        browser: `Chromium ${version}`,
        device: `${process.platform}/${process.arch} Web Audio 48 kHz synthetic duplex, muted`,
        models: {
          llm: config.llm.model,
          asr: config.asr.model,
          tts: config.tts.model,
          voice: config.tts.voice,
          ttsHz: config.tts.sample_rate,
        },
        vad: config.vad,
        groups: [],
      };
      channels.push(channel);
      await p.evaluate(() => {
        window.allowed = true;
      });
      for (const kind of ["mic", "playback", "asr"]) await check(p, kind);
      for (let i = 0; i < runs; i++) {
        channel.groups.push(await group(p, state));
        console.log(mode, i + 1, "/", runs);
      }
      if ((await history()).length !== runs)
        throw new Error("会话数与样本组数不一致");
    },
  });
  return {
    schema: 1,
    synthesis: "whole",
    environment: "loopback",
    samples,
    channels,
  };
}
module.exports = { collect };
