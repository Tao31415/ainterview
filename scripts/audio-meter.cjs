const assert = require("node:assert/strict");

// Observe the rendered signal in the audio graph without changing it.
// A partially silent 128-sample render quantum can misidentify an isolated
// tone at its edge. Use 10 ms windows independent of the browser block size.
function meter() {
  class Meter extends AudioWorkletProcessor {
    samples = new Float32Array(Math.round(sampleRate * 0.01));
    used = 0;

    strength(frequency) {
      let re = 0;
      let im = 0;
      const step = (2 * Math.PI * frequency) / sampleRate;
      for (let i = 0; i < this.samples.length; i++) {
        re += this.samples[i] * Math.cos(step * i);
        im += this.samples[i] * Math.sin(step * i);
      }
      return Math.hypot(re, im) / this.samples.length;
    }

    process(inputs, outputs) {
      const data = inputs[0][0];
      if (!data) return true;
      outputs[0][0].set(data);
      for (let i = 0; i < data.length; i++) {
        this.samples[this.used++] = data[i];
        if (this.used < this.samples.length) continue;
        this.used = 0;
        // Report both tones if they mix, even if one is quieter.
        for (const hz of [440, 880]) {
          if (this.strength(hz) > 0.035)
            this.port.postMessage({
              at: (currentFrame + i + 1) / sampleRate,
              hz,
            });
        }
      }
      return true;
    }
  }
  registerProcessor("answer-meter", Meter);
}

// Install after the session has ended so live capture and TTS are untouched.
function observe(processor) {
  const module = URL.createObjectURL(
    new Blob([processor], { type: "text/javascript" }),
  );
  window.rendered = [];
  window.AudioContext = class extends AudioContext {
    async resume() {
      await super.resume();
      await this.audioWorklet.addModule(module);
      const events = [];
      window.rendered.push(events);
      this.meter = new AudioWorkletNode(this, "answer-meter");
      this.meter.port.onmessage = ({ data }) => events.push(data);
      this.meter.connect(this.destination);
    }
    createBufferSource() {
      const source = super.createBufferSource();
      const connect = source.connect.bind(source);
      source.connect = (dest, ...rest) =>
        connect(dest === this.destination ? this.meter : dest, ...rest);
      return source;
    }
  };
}

function verifyMarker(events, hz) {
  assert.ok(events.length >= 65, "less than 650 ms of rendered tone");
  assert.ok(
    events.every((e) => e.hz === hz),
    "adjacent voice mixed into playback",
  );
  const at = events.map((e) => e.at);
  const length = at.at(-1) - at[0] + 0.01;
  assert.ok(length > 0.92 && length < 1.08, `wrong playback length ${length}`);
  const pauses = at
    .slice(1)
    .map((t, i) => t - at[i] - 0.01)
    .filter((gap) => gap > 0.08);
  assert.equal(pauses.length, 1);
  assert.ok(pauses[0] > 0.14 && pauses[0] < 0.26, `lost pause: ${pauses[0]}`);
  return {
    hz,
    durationMs: Math.round(length * 1000),
    pauseMs: Math.round(pauses[0] * 1000),
  };
}

module.exports = { meter, observe, verifyMarker };
