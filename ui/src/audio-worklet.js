// Audio capture worklet: converts floating-point microphone samples to 16-bit
// PCM and posts each chunk to the main thread for uplink transmission.
class CaptureProcessor extends AudioWorkletProcessor {
  process(inputs) {
    const input = inputs[0];
    const channel = input?.[0];
    if (channel && channel.length > 0) {
      const int16 = new Int16Array(channel.length);
      for (let i = 0; i < channel.length; i++) {
        const sample = Math.max(-1, Math.min(1, channel[i]));
        int16[i] = sample < 0 ? sample * 0x8000 : sample * 0x7fff;
      }
      const buffer = new ArrayBuffer(int16.byteLength);
      new Int16Array(buffer).set(int16);
      this.port.postMessage(buffer, [buffer]);
    }
    return true;
  }
}

registerProcessor("capture-processor", CaptureProcessor);
