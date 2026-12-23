// Audio pipeline for the UI: captures microphone audio at 48kHz, encodes
// 20ms Opus frames with WebCodecs AudioEncoder, and uplinks one Opus packet
// per binary WebSocket frame. Downlink Opus packets are decoded with
// AudioDecoder and scheduled sequentially for playback (ADR 0017).

const OPUS_SAMPLE_RATE = 48000;
const FRAME_SAMPLES = 960; // 20ms at 48kHz mono
const FRAME_DURATION_US = 20000;
const OPUS_BITRATE = 24000;

export interface AudioPipe {
  start: () => Promise<void>;
  stop: () => void;
  play: (data: ArrayBuffer) => void;
  stopPlayback: () => void;
}

function webCodecsSupported(): boolean {
  return (
    typeof AudioEncoder !== "undefined" && typeof AudioDecoder !== "undefined"
  );
}

export function createAudioPipe(
  sendBinary: (data: ArrayBuffer) => void,
): AudioPipe {
  let captureCtx: AudioContext | null = null;
  let playbackCtx: AudioContext | null = null;
  let stream: MediaStream | null = null;
  let workletNode: AudioWorkletNode | null = null;
  let encoder: AudioEncoder | null = null;
  let decoder: AudioDecoder | null = null;
  const pending = new Int16Array(FRAME_SAMPLES);
  let pendingLen = 0;
  let captureTimestamp = 0;
  let decodeTimestamp = 0;
  let nextPlayTime = 0;
  const scheduledSources = new Set<AudioBufferSourceNode>();

  async function start() {
    if (!webCodecsSupported()) {
      throw new Error(
        "当前浏览器不支持 WebCodecs（AudioEncoder/AudioDecoder），请使用新版 Chrome/Edge/Firefox/Safari",
      );
    }
    const config: AudioEncoderConfig = {
      codec: "opus",
      sampleRate: OPUS_SAMPLE_RATE,
      numberOfChannels: 1,
      bitrate: OPUS_BITRATE,
    };
    const support = await AudioEncoder.isConfigSupported(config);
    if (!support.supported) {
      throw new Error("当前浏览器不支持 Opus 编码");
    }

    stream = await navigator.mediaDevices.getUserMedia({ audio: true });
    captureCtx = new AudioContext({ sampleRate: OPUS_SAMPLE_RATE });
    await captureCtx.audioWorklet.addModule(
      new URL("./audio-worklet.js", import.meta.url),
    );

    encoder = new AudioEncoder({
      output: (chunk) => {
        const bytes = new Uint8Array(chunk.byteLength);
        chunk.copyTo(bytes);
        sendBinary(bytes.buffer);
      },
      error: (error) => console.error("audio encoder error", error),
    });
    encoder.configure(config);
    pendingLen = 0;
    captureTimestamp = 0;

    const source = captureCtx.createMediaStreamSource(stream);
    workletNode = new AudioWorkletNode(captureCtx, "capture-processor");
    workletNode.port.onmessage = (event: MessageEvent) => {
      const chunk = new Int16Array(event.data as ArrayBuffer);
      for (let i = 0; i < chunk.length; i++) {
        pending[pendingLen++] = chunk[i];
        if (pendingLen === FRAME_SAMPLES) {
          encodeFrame(pending);
          pendingLen = 0;
        }
      }
    };
    source.connect(workletNode);
  }

  function encodeFrame(samples: Int16Array) {
    if (!encoder) return;
    const float32 = new Float32Array(FRAME_SAMPLES);
    for (let i = 0; i < FRAME_SAMPLES; i++) {
      float32[i] = samples[i] / 0x8000;
    }
    const audioData = new AudioData({
      format: "f32-planar",
      sampleRate: OPUS_SAMPLE_RATE,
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
      playbackCtx = new AudioContext({ sampleRate: OPUS_SAMPLE_RATE });
    }
    if (!decoder) {
      decoder = new AudioDecoder({
        output: (audioData) => scheduleAudio(audioData),
        error: (error) => console.error("audio decoder error", error),
      });
      decoder.configure({
        codec: "opus",
        sampleRate: OPUS_SAMPLE_RATE,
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
    if (!playbackCtx) return;
    const buffer = playbackCtx.createBuffer(1, frames, sampleRate);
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
    if (!webCodecsSupported()) return;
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
      decoder.close();
      decoder = null;
    }
    decodeTimestamp = 0;
  }

  function stop() {
    stopPlayback();
    workletNode?.disconnect();
    workletNode = null;
    for (const track of stream?.getTracks() ?? []) {
      track.stop();
    }
    stream = null;
    encoder?.close();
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
