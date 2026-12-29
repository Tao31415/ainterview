// Audio pipeline for the UI. Browsers with WebCodecs capture 48kHz mono,
// encode 20ms Opus frames, and decode downlink Opus packets. Browsers without
// WebCodecs fall back to raw 48kHz mono S16LE PCM frames selected via
// /ws?audio=pcm (ADR 0025).

const WIRE_SAMPLE_RATE = 48000;
const FRAME_SAMPLES = 960; // 20ms at 48kHz mono
const FRAME_DURATION_US = 20000;
const OPUS_BITRATE = 24000;

export type AudioWireFormat = "opus" | "pcm";

export interface AudioPipe {
  start: () => Promise<void>;
  stop: () => void;
  play: (data: ArrayBuffer) => void;
  stopPlayback: () => void;
}

function hasWebCodecsAudio(): boolean {
  return (
    typeof AudioEncoder !== "undefined" &&
    typeof AudioDecoder !== "undefined" &&
    typeof AudioData !== "undefined" &&
    typeof EncodedAudioChunk !== "undefined"
  );
}

// `?audio=pcm` or `?audio=opus` overrides automatic selection, which is useful
// for exercising the fallback on a browser that also supports WebCodecs.
export function preferredAudioFormat(): AudioWireFormat {
  const override =
    typeof window !== "undefined"
      ? new URLSearchParams(window.location.search).get("audio")
      : null;
  if (override === "pcm" || override === "opus") {
    return override;
  }
  return hasWebCodecsAudio() ? "opus" : "pcm";
}

export function createAudioPipe(
  sendBinary: (data: ArrayBuffer) => void,
): AudioPipe {
  const format = preferredAudioFormat();
  let captureCtx: AudioContext | null = null;
  let playbackCtx: AudioContext | null = null;
  let stream: MediaStream | null = null;
  let workletNode: AudioWorkletNode | null = null;
  let encoder: AudioEncoder | null = null;
  let decoder: AudioDecoder | null = null;
  const pending = new Int16Array(FRAME_SAMPLES);
  let pendingLen = 0;
  let captureGeneration = 0;
  let captureTimestamp = 0;
  let decodeTimestamp = 0;
  let nextPlayTime = 0;
  const scheduledSources = new Set<AudioBufferSourceNode>();

  async function start() {
    const generation = ++captureGeneration;
    try {
      const mic = await navigator.mediaDevices.getUserMedia({ audio: true });
      if (generation !== captureGeneration) {
        for (const track of mic.getTracks()) track.stop();
        return;
      }
      stream = mic;
      captureCtx = new AudioContext({ sampleRate: WIRE_SAMPLE_RATE });
      if (captureCtx.sampleRate !== WIRE_SAMPLE_RATE) {
        throw new Error(
          `AudioContext 无法以 48kHz 运行（实际 ${captureCtx.sampleRate}Hz）`,
        );
      }
      await captureCtx.audioWorklet.addModule(
        new URL("./audio-worklet.js", import.meta.url),
      );

      if (generation !== captureGeneration) return;
      if (format === "opus") {
        const config: AudioEncoderConfig = {
          codec: "opus",
          sampleRate: WIRE_SAMPLE_RATE,
          numberOfChannels: 1,
          bitrate: OPUS_BITRATE,
        };
        const support = await AudioEncoder.isConfigSupported(config);
        if (generation !== captureGeneration) return;
        if (!support.supported) {
          throw new Error("当前浏览器不支持 Opus 编码");
        }
        encoder = new AudioEncoder({
          output: (chunk) => {
            if (generation !== captureGeneration) return;
            const bytes = new Uint8Array(chunk.byteLength);
            chunk.copyTo(bytes);
            sendBinary(bytes.buffer);
          },
          error: (error) => console.error("audio encoder error", error),
        });
        encoder.configure(config);
      }

      pendingLen = 0;
      captureTimestamp = 0;
      const source = captureCtx.createMediaStreamSource(stream);
      workletNode = new AudioWorkletNode(captureCtx, "capture-processor");
      workletNode.port.onmessage = (event: MessageEvent) => {
        if (generation !== captureGeneration) return;
        const chunk = new Int16Array(event.data as ArrayBuffer);
        for (let i = 0; i < chunk.length; i++) {
          pending[pendingLen++] = chunk[i];
          if (pendingLen === FRAME_SAMPLES) {
            sendFrame(pending);
            pendingLen = 0;
          }
        }
      };
      source.connect(workletNode);
      // The worklet has no audible output; connecting it to the destination
      // makes the browser pull its process() callback.
      workletNode.connect(captureCtx.destination);
      void captureCtx.resume().catch(() => {});
    } catch (err) {
      if (generation !== captureGeneration) return;
      stop();
      throw err;
    }
  }

  function sendFrame(samples: Int16Array) {
    if (format === "pcm") {
      sendBinary(samples.slice().buffer as ArrayBuffer);
      return;
    }
    encodeOpusFrame(samples);
  }

  function encodeOpusFrame(samples: Int16Array) {
    if (!encoder) return;
    const float32 = new Float32Array(FRAME_SAMPLES);
    for (let i = 0; i < FRAME_SAMPLES; i++) {
      float32[i] = samples[i] / 0x8000;
    }
    const audioData = new AudioData({
      format: "f32-planar",
      sampleRate: WIRE_SAMPLE_RATE,
      numberOfFrames: FRAME_SAMPLES,
      numberOfChannels: 1,
      timestamp: captureTimestamp,
      data: float32,
    });
    captureTimestamp += FRAME_DURATION_US;
    encoder.encode(audioData);
    audioData.close();
  }

  function ensurePlayback() {
    if (!playbackCtx) {
      playbackCtx = new AudioContext();
      void playbackCtx.resume().catch(() => {});
    }
    if (format === "opus" && !decoder) {
      const current = new AudioDecoder({
        output: (audioData) => {
          if (decoder === current) scheduleAudio(audioData);
          else audioData.close();
        },
        error: (error) => console.error("audio decoder error", error),
      });
      decoder = current;
      decoder.configure({
        codec: "opus",
        sampleRate: WIRE_SAMPLE_RATE,
        numberOfChannels: 1,
      });
      decodeTimestamp = 0;
    }
  }

  function scheduleAudio(audioData: AudioData) {
    const frames = audioData.numberOfFrames;
    const samples = new Float32Array(frames);
    audioData.copyTo(samples, { planeIndex: 0, format: "f32-planar" });
    const sampleRate = audioData.sampleRate;
    audioData.close();
    scheduleSamples(samples, sampleRate);
  }

  function scheduleSamples(
    samples: Float32Array<ArrayBuffer>,
    sampleRate: number,
  ) {
    if (!playbackCtx || samples.length === 0) return;
    const buffer = playbackCtx.createBuffer(1, samples.length, sampleRate);
    buffer.copyToChannel(samples, 0);
    const source = playbackCtx.createBufferSource();
    source.buffer = buffer;
    source.connect(playbackCtx.destination);
    source.onended = () => {
      scheduledSources.delete(source);
    };
    scheduledSources.add(source);
    const startAt = Math.max(playbackCtx.currentTime, nextPlayTime);
    source.start(startAt);
    nextPlayTime = startAt + buffer.duration;
  }

  function play(data: ArrayBuffer) {
    if (format === "pcm") {
      const samples = Math.floor(data.byteLength / 2);
      if (samples === 0) return;
      ensurePlayback();
      const view = new DataView(data);
      const pcm = new Float32Array(samples);
      for (let i = 0; i < samples; i++) {
        pcm[i] = view.getInt16(i * 2, true) / 0x8000;
      }
      scheduleSamples(pcm, WIRE_SAMPLE_RATE);
      return;
    }
    if (!hasWebCodecsAudio()) return;
    ensurePlayback();
    if (!decoder) return;
    const chunk = new EncodedAudioChunk({
      type: "key",
      timestamp: decodeTimestamp,
      data: new Uint8Array(data),
    });
    decodeTimestamp += FRAME_DURATION_US;
    decoder.decode(chunk);
  }

  function stopPlayback() {
    for (const source of scheduledSources) {
      try {
        source.stop();
      } catch {
        // Source may have already ended.
      }
    }
    scheduledSources.clear();
    nextPlayTime = 0;
    if (decoder) {
      if (decoder.state !== "closed") decoder.close();
      decoder = null;
    }
    decodeTimestamp = 0;
  }

  function stop() {
    captureGeneration++;
    stopPlayback();
    if (workletNode) workletNode.port.onmessage = null;
    workletNode?.disconnect();
    workletNode = null;
    for (const track of stream?.getTracks() ?? []) {
      track.stop();
    }
    stream = null;
    if (encoder && encoder.state !== "closed") encoder.close();
    encoder = null;
    pendingLen = 0;
    captureTimestamp = 0;
    captureCtx?.close();
    captureCtx = null;
    playbackCtx?.close();
    playbackCtx = null;
  }

  return { start, stop, play, stopPlayback };
}
