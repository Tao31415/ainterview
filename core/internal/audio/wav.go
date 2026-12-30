package audio

import "encoding/binary"

// EncodeWAV wraps raw 16-bit mono PCM in a RIFF/WAVE container. ASR
// transcription endpoints accept WAV but not bare PCM, so uplink PCM is
// wrapped before transcription (ADR 0016).
func EncodeWAV(pcm []byte, sampleRate int) []byte {
	return append(WAVHeader(uint32(len(pcm)), sampleRate), pcm...)
}

// WAVHeader can also prefix a bounded stream of samples from disk.
func WAVHeader(dataLen uint32, sampleRate int) []byte {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	buf := make([]byte, 44)

	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 36+dataLen)
	copy(buf[8:12], "WAVE")

	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:24], 1) // mono
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(sampleRate*2)) // byte rate
	binary.LittleEndian.PutUint16(buf[32:34], 2)                    // block align
	binary.LittleEndian.PutUint16(buf[34:36], 16)                   // bits per sample

	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], dataLen)
	return buf
}
