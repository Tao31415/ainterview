// Installed only in the isolated Chromium context. Never request a real mic.
function devices() {
  if (location.protocol !== "http:") return;
  const NativeContext = window.AudioContext;
  const stamp = () => performance.now();
  const events = [];
  let uplink = 0;
  let negotiated = false;
  let flow;
  function trace(kind, reply, index, samples, attempt) {
    if (flow)
      flow.wire.push({ kind, at: stamp(), reply, index, samples, attempt });
  }
  const record = ({ type, data }) => {
    if (type === "hello") negotiated = data?.duplex === 1;
    if (
      type === "audio.progress" ||
      type === "audio.duck" ||
      (type === "audio.playback" && data.result === "ready")
    )
      trace(
        type,
        data.reply_id,
        data.segment_index,
        data.played_samples,
        data.attempt,
      );
    if (
      ![
        "audio.segment.end",
        "audio.reply.end",
        "audio.reply.status",
        "audio.playback",
        "audio.resume",
        "asr.result",
        "llm.done",
      ].includes(type)
    )
      return;
    const {
      reply_id,
      segment_index,
      attempt,
      result,
      confirmed,
      resume_from,
      fallback,
      text_length,
    } = data;
    events.push({
      kind: type,
      at: stamp(),
      reply: reply_id,
      index: segment_index,
      attempt,
      result,
      confirmed,
      resumeFrom: resume_from,
      fallback,
      characters: text_length,
    });
  };
  const NativeSocket = window.WebSocket;
  window.WebSocket = class extends NativeSocket {
    send(data) {
      if (typeof data !== "string") uplink++;
      else record(JSON.parse(data));
      super.send(data);
    }
    constructor(...args) {
      super(...args);
      this.addEventListener("message", ({ data }) => {
        if (typeof data !== "string") {
          const view = new DataView(data);
          if (flow)
            trace(
              "packet",
              view.getUint32(0),
              view.getUint32(4),
              new URL(this.url).searchParams.get("audio") === "pcm"
                ? (data.byteLength - 8) / 2
                : 960,
            );
          const prev = events.at(-1);
          if (
            prev?.kind !== "packet" ||
            prev.reply !== view.getUint32(0) ||
            prev.index !== view.getUint32(4)
          ) {
            events.push({
              kind: "packet",
              at: stamp(),
              reply: view.getUint32(0),
              index: view.getUint32(4),
            });
          }
          return;
        }
        const env = JSON.parse(data);
        record(env);
        if (env.type === "barge-in")
          events.push({ kind: env.type, at: stamp() });
        if (env.type === "error")
          events.push({
            kind: "error",
            at: stamp(),
            stage: env.data.kind,
            reply: env.data.reply_id,
          });
      });
    }
  };

  let stream;
  let check;
  navigator.mediaDevices.getUserMedia = async () => {
    if (!window.allowed) throw new DOMException("denied", "NotAllowedError");
    if (stream) return stream;
    check = new NativeContext();
    const dest = check.createMediaStreamDestination();
    await check.resume();

    return dest.stream;
  };

  // One worklet observes the generated microphone and the UI's audio output
  // on a common sample clock. Its own output stays silent. Do not infer
  // playback from packet delivery, source.start(), source.stop() or onended.
  window.beginSampleGroup = async (processor, measure = false) => {
    flow = measure
      ? { negotiated, wire: [], reduced: [], scheduled: [] }
      : undefined;
    await check?.close();
    check = null;
    const ctx = new NativeContext({ sampleRate: 48000 });
    const url = URL.createObjectURL(
      new Blob([processor], { type: "text/javascript" }),
    );
    try {
      await ctx.audioWorklet.addModule(url);
    } finally {
      URL.revokeObjectURL(url);
    }
    const tap = new AudioWorkletNode(ctx, "baseline-tap", {
      numberOfInputs: 2,
      processorOptions: { measure },
    });
    tap.connect(ctx.destination);
    const dest = ctx.createMediaStreamDestination();
    stream = dest.stream;
    // A cross-context MediaStream bridge can buffer or replay chunks. Feed
    // the UI's real capture worklet directly from the observed input bus.
    const mic = ctx.createGain();
    // Keep sending the same silent frames as an open microphone between
    // utterances. A disconnected bus cannot advance the silence endpoint.
    const silence = ctx.createConstantSource();
    silence.offset.value = 0;
    silence.connect(mic);
    silence.start();
    mic.connect(tap, 0, 0);
    ctx.createMediaStreamSource = () => mic;
    const speaker = ctx.createGain();
    speaker.connect(tap, 0, 1);
    speaker.connect(ctx.destination);
    // Observe the final gain stage after attenuation, including its recovery.
    const createGain = ctx.createGain.bind(ctx);
    ctx.createGain = () => {
      const gain = createGain();
      const connect = gain.connect.bind(gain);
      gain.connect = (target, ...args) =>
        connect(target === ctx.destination ? speaker : target, ...args);
      return gain;
    };
    const createSource = ctx.createBufferSource.bind(ctx);
    ctx.createBufferSource = () => {
      const source = createSource();
      if (flow) {
        const start = source.start.bind(source);
        source.start = (at, ...rest) => {
          const sample = (t) => Math.round(t * ctx.sampleRate);
          flow.scheduled.push([
            sample(ctx.currentTime),
            sample(at),
            sample(source.buffer.duration),
          ]);
          return start(at, ...rest);
        };
      }
      const connect = source.connect.bind(source);
      source.connect = (target, ...args) =>
        connect(target === ctx.destination ? speaker : target, ...args);
      return source;
    };
    // Simulate one duplex device. The UI closes capture and playback
    // separately, so closing this shared test device must be idempotent.
    const close = ctx.close.bind(ctx);
    ctx.close = () => (ctx.state === "closed" ? Promise.resolve() : close());
    window.AudioContext = new Proxy(NativeContext, { construct: () => ctx });
    await ctx.resume();
    const rate = ctx.sampleRate;
    const spans = [[], []];
    // A separate nonzero-input track proves the low-amplitude control
    // reached the graph even though it never crosses the speech threshold.
    const signal = [];

    let frame = 0;
    tap.port.onmessage = ({ data }) => {
      frame = data.through;
      for (const [channel, first, last] of data.ranges) {
        const list =
          channel === 3
            ? flow.reduced
            : channel === 2
              ? signal
              : spans[channel];
        const prev = list.at(-1);
        // Ignore zero crossings, preserve pauses and any resumption.
        if (prev && first - prev[1] < rate * 0.01) prev[1] = last;
        else list.push([first, last]);
      }
    };
    events.length = 0;
    uplink = 0;
    window.probe = {
      close: () => ctx.close(),
      emit({ speechMs, backgroundMs }) {
        const buffer = ctx.createBuffer(
          1,
          (rate * (speechMs.reduce((a, b) => a + b, 0) + backgroundMs)) / 1000,
          rate,
        );
        const samples = buffer.getChannelData(0);
        let i = 0;
        for (const [k, ms] of speechMs.entries()) {
          const end = i + (rate * ms) / 1000;
          for (; i < end; i++)
            if (k % 2 === 0)
              samples[i] = 0.28 * Math.sin((2 * Math.PI * 440 * i) / rate);
        }
        if (backgroundMs) {
          let seed = 17;
          for (let j = 0; j < samples.length; j++) {
            seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0;
            samples[j] += 0.006 * (seed / 2147483648 - 1);
          }
        }
        const src = createSource();
        src.buffer = buffer;
        src.connect(mic);
        const origin = stamp() - ctx.currentTime * 1000;
        const startFrame = Math.round(ctx.currentTime * rate) + 2400;
        src.start(startFrame / rate);
        return { origin, startFrame, uplink, cursor: events.length };
      },
      snapshot() {
        return { events, spans, signal, frame, rate, uplink, flow };
      },
    };
  };
  window.releaseSampleGroup = async () => {
    flow = undefined;
    await window.probe.close();
    window.AudioContext = NativeContext;
    stream = undefined;
  };
}

// Runs on the render thread. Send frame indices only, never audio samples.
function worklet() {
  class Tap extends AudioWorkletProcessor {
    constructor(options) {
      super();
      this.measure = options.processorOptions.measure;
    }
    process(inputs, outputs) {
      const ranges = [];
      for (const [channel, input] of inputs.entries()) {
        const samples = input[0];
        if (!samples) continue;
        if (this.measure && channel === 1) {
          // Full synthetic amplitude is 0.153. A quarter is about 0.038.
          let peak = 0;
          for (const value of samples) peak = Math.max(peak, Math.abs(value));
          if (peak > 0.02 && peak < 0.06)
            ranges.push([3, currentFrame, currentFrame + samples.length]);
        }
        let first = 0;
        let end = samples.length;
        if (channel === 0) {
          while (first < end && !samples[first]) first++;
          while (end > first && !samples[end - 1]) end--;
          if (end > first)
            ranges.push([2, currentFrame + first, currentFrame + end]);
        }
        while (first < end && Math.abs(samples[first]) < 0.01) first++;
        while (end > first && Math.abs(samples[end - 1]) < 0.01) end--;
        if (end > first)
          ranges.push([channel, currentFrame + first, currentFrame + end]);
      }
      if (ranges.length || currentFrame % 1024 === 0)
        this.port.postMessage({
          ranges,
          through: currentFrame + outputs[0][0].length,
        });
      return true;
    }
  }
  registerProcessor("baseline-tap", Tap);
}

module.exports = { devices, processor: `(${worklet.toString()})()` };
