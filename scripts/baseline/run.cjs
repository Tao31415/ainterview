const fs = require("node:fs");
const { profiles, stimuli } = require("./cases.cjs");
const { check, click, visible, runBrowser } = require("../browser-fixture.cjs");
const { devices, processor } = require("./probe.cjs");
const { sync } = require("./timing.cjs");
const { samples, provider, mark } = require("./provider.cjs");

const { evidence } = require("./evidence.cjs");

async function group(p, state, detail, name) {
  await check(p, "tts");
  await click(p, "仅文字开始");
  await visible(p.getByTestId("transcript"), "请介绍一个项目");
  await visible(
    p.getByTestId("playback-mode"),
    state.playback === "whole" ? "整段合成" : "短句合成",
  );
  const id = await p
    .getByTestId("active-practice")
    .getAttribute("data-session");
  const start = await sync(p, state);
  await p.evaluate(
    ([source, measure]) => window.beginSampleGroup(source, measure),
    [processor, state.measure],
  );
  await click(p, "开启麦克风");
  await visible(p, "关闭麦克风");
  // Wait for the first live microphone frames, not just React's button.
  await p.waitForFunction(() => window.probe.snapshot().uplink >= 10);
  const turns = [];
  const capture = { turns, name };
  state.groups.push(capture);
  state.measuring = true;
  for (const sample of name ? stimuli(name) : samples) {
    const row = {
      sample: sample.name,
      core: [],
      asr: [],
      chat: [],
      requests: [],
    };
    turns.push(row);
    Object.assign(row, await p.evaluate((s) => window.probe.emit(s), sample));
    // A second utterance during the old response is the fifth sample.
    // Keep listening past the entire old queue to catch a late resumption.
    try {
      const deadline =
        performance.now() + (row.sample === "long" ? 24000 : 5500);
      // Input splitting or a late previous acknowledgement must never select
      // another reply. Wait for the ID published for this exact uplink range.
      let reply;
      if (row.sample === "long" || (!name && row.sample === "failure")) {
        while (!reply && performance.now() < deadline) {
          reply = row.core.find((e) => e.kind === "published")?.reply;
          if (!reply) await new Promise((resolve) => setTimeout(resolve, 10));
        }
      }
      await p.waitForFunction(
        ({ startFrame, sample, reply, name, stimulusMs }) => {
          const { events, spans, frame, rate } = window.probe.snapshot();
          if (name && sample !== "interrupt")
            return (
              frame > startFrame + rate * (sample === "pause" ? 2.35 : 1.95)
            );
          if (sample === "failure")
            return (
              events.some(
                (e) => e.kind === "error" && reply && e.reply === reply,
              ) && frame > startFrame + rate * 1.95
            );
          if (sample === "long") {
            return (
              reply &&
              events.some(
                (e) =>
                  e.reply === reply &&
                  (e.kind === "audio.reply.end" ||
                    e.kind === "audio.reply.status") &&
                  e.result === "ready",
              )
            );
          }
          // The low-level background continues after speech ends. Never
          // let it overlap the next stimulus even if playback finishes early.
          if (frame < startFrame + (rate * stimulusMs) / 1000) return false;
          const first = spans[1].find(([a]) => a >= startFrame);
          return (
            first &&
            frame - first[0] > rate * (sample === "interrupt" ? 0.16 : 0.55)
          );
        },
        {
          startFrame: row.startFrame,
          sample: row.sample,
          stimulusMs: sample.speechMs.reduce(
            (a, b) => a + b,
            sample.backgroundMs,
          ),
          reply,
          name,
        },
        { timeout: Math.max(1, deadline - performance.now()) },
      );
    } catch (err) {
      if (err.name !== "TimeoutError") throw err;
      row.timeout = true;
    }
  }
  const observed = await p.evaluate(() => window.probe.snapshot());
  if (name) capture.windowEnd = performance.now();
  const end = await sync(p, state);
  state.measuring = false;
  await click(p, "结束会话");
  await visible(p, "空闲");
  await p.evaluate(() => window.releaseSampleGroup());
  return Object.assign(capture, observed, {
    sync: [start, end],
    evidence: await evidence(detail, id),
  });
}

async function collect(
  runs,
  playback = "whole",
  profile = null,
  policy = null,
) {
  const channels = [];
  await runBrowser({
    devices,
    playback,
    provider,
    mark,
    loopback: true,
    duplex: policy === true,
    seed(dir) {
      if (profile)
        fs.writeFileSync(
          `${dir}/config.yaml`,
          `vad:\n  silence_ms: ${profile.silence}\n`,
          { flag: "wx", mode: 0o600 },
        );
    },
    async run({ p, mode, state, version, history, detail }) {
      const config = await p.evaluate(async () =>
        (await fetch("/config")).json(),
      );
      if (config.tts.playback_mode !== playback)
        throw new Error("播报模式未生效");
      state.playback = playback;
      state.measure = policy !== null;
      state.duplex = policy === true;
      await visible(
        p.getByTestId("duplex-mode"),
        state.duplex ? "已开启" : "已关闭",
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
        for (const name of profile?.cases ?? [undefined])
          channel.groups.push(await group(p, state, detail, name));
        console.log(playback, mode, i + 1, "/", runs);
      }
      if (state.unmatched) channel.unmatched = true;
      if ((await history()).length !== channel.groups.length)
        throw new Error("会话数与样本组数不一致");
    },
  });
  return {
    ...(policy === null ? {} : { duplex: policy }),
    schema: profile ? "cases" : 3,
    synthesis: playback,
    replyAudio: 1,
    environment: "loopback",
    samples: profile ? profile.cases.map(stimuli) : samples,
    channels,
  };
}
async function counterexamples(runs) {
  const captures = [];
  for (const profile of profiles)
    captures.push(await collect(runs, "whole", profile));
  return { schema: "loopback-cases-1", runs, captures };
}
module.exports = { collect, counterexamples };
