// Audio pipeline for the UI: captures microphone audio as 16-bit PCM and
// uplinks it via sendBinary; plays downlink 16-bit PCM received from Core.

export interface AudioPipe {
  start: () => Promise<void>;
  stop: () => void;
  play: (data: ArrayBuffer) => void;
  stopPlayback: () => void;
}

export function createAudioPipe(
  sendBinary: (data: ArrayBuffer) => void,
): AudioPipe {
  let captureCtx: AudioContext | null = null;
  let playbackCtx: AudioContext | null = null;
  let stream: MediaStream | null = null;
  let workletNode: AudioWorkletNode | null = null;
  let currentSource: AudioBufferSourceNode | null = null;

  async function start() {
    stream = await navigator.mediaDevices.getUserMedia({ audio: true });
    captureCtx = new AudioContext();
    playbackCtx = new AudioContext();

    await captureCtx.audioWorklet.addModule(
      new URL("./audio-worklet.js", import.meta.url),
    );

    const source = captureCtx.createMediaStreamSource(stream);
    workletNode = new AudioWorkletNode(captureCtx, "capture-processor");
    workletNode.port.onmessage = (event: MessageEvent) => {
      sendBinary(event.data as ArrayBuffer);
    };
    source.connect(workletNode);
  }

  function play(data: ArrayBuffer) {
    if (!playbackCtx) return;
    stopPlayback();
    const int16 = new Int16Array(data);
    const float32 = new Float32Array(int16.length);
    for (let i = 0; i < int16.length; i++) {
      float32[i] = int16[i] / 0x8000;
    }
    const buffer = playbackCtx.createBuffer(
      1,
      float32.length,
      playbackCtx.sampleRate,
    );
    buffer.copyToChannel(float32, 0);
    const source = playbackCtx.createBufferSource();
    source.buffer = buffer;
    source.connect(playbackCtx.destination);
    source.onended = () => {
      if (currentSource === source) currentSource = null;
    };
    currentSource = source;
    source.start();
  }

  function stopPlayback() {
    if (currentSource) {
      currentSource.stop();
      currentSource = null;
    }
  }

  function stop() {
    stopPlayback();
    workletNode?.disconnect();
    for (const track of stream?.getTracks() ?? []) {
      track.stop();
    }
    captureCtx?.close();
    playbackCtx?.close();
    captureCtx = null;
    playbackCtx = null;
    stream = null;
    workletNode = null;
  }

  return { start, stop, play, stopPlayback };
}
