package transport

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// voicePipeline orchestrates the speech path for a single connection: uplink
// Opus packets are decoded to PCM, segmented by VAD, each completed utterance
// is transcribed by ASR, the transcript drives the LLM, and the reply is
// synthesized by TTS and encoded to Opus for downlink playback (ADR 0008,
// 0015, 0016, 0017).
type voicePipeline struct {
	conn          *websocket.Conn
	writeMu       sync.Mutex
	segmenter     *audio.Segmenter
	encoder       *audio.OpusEncoder
	decoder       *audio.OpusDecoder
	sampleRate    int
	ttsSampleRate int
	asr           model.ASR
	llm           model.LLM
	tts           model.TTS
	sess          *session.Session
	store         *storage.Store
	constraint    interview.Constraint
	pcmMode       bool
	pcmUplink     *audio.StreamResampler
	respCancel    context.CancelFunc
	respDone      chan struct{}
}

func newVoicePipeline(
	conn *websocket.Conn,
	asr model.ASR,
	tts model.TTS,
	llm model.LLM,
	sess *session.Session,
	store *storage.Store,
	constraint interview.Constraint,
	vadCfg config.VADConfig,
	ttsSampleRate int,
	pcmMode bool,
) (*voicePipeline, error) {
	encoder, err := audio.NewOpusEncoder()
	if err != nil {
		return nil, err
	}
	decoder, err := audio.NewOpusDecoder(vadCfg.SampleRate)
	if err != nil {
		return nil, err
	}
	if ttsSampleRate <= 0 {
		ttsSampleRate = 24000
	}
	v := &voicePipeline{
		conn:          conn,
		segmenter:     audio.NewSegmenter(vadCfg),
		encoder:       encoder,
		decoder:       decoder,
		sampleRate:    vadCfg.SampleRate,
		ttsSampleRate: ttsSampleRate,
		asr:           asr,
		tts:           tts,
		llm:           llm,
		sess:          sess,
		store:         store,
		constraint:    constraint,
		pcmMode:       pcmMode,
	}
	if pcmMode {
		v.pcmUplink = audio.NewStreamResampler(audio.OpusSampleRate, vadCfg.SampleRate)
	}
	return v, nil
}

// feed decodes one uplink Opus packet (or accepts one 48kHz PCM fallback
// chunk), appends the decoded PCM to storage, feeds the segmenter, emits
// barge-in on speech onset, and starts a response when an utterance completes.
func (v *voicePipeline) feed(ctx context.Context, frame []byte) {
	var pcm []byte
	if v.pcmMode {
		pcm = v.pcmUplink.Feed(frame)
	} else {
		var err error
		pcm, err = v.decoder.Decode(frame)
		if err != nil {
			v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{Message: err.Error()}})
			return
		}
	}
	if len(pcm) == 0 {
		return
	}
	if err := v.store.AppendAudio(pcm); err != nil {
		log.Printf("transport: persist audio: %v", err)
	}
	onset, utterance := v.segmenter.Append(pcm)
	if onset {
		v.bargeIn()
	}
	if len(utterance) > 0 {
		v.startResponse(ctx, utterance)
	}
}

// bargeIn stops any in-flight response (cancelling TTS synthesis) and signals
// the UI to stop playback (ADR 0004).
func (v *voicePipeline) bargeIn() {
	v.cancelResponse()
	v.writeEnv(context.Background(), Envelope{Type: FrameBargeIn})
}

// startResponse runs the ASR → LLM → TTS chain for a completed utterance in a
// goroutine so the read loop keeps feeding audio.
func (v *voicePipeline) startResponse(ctx context.Context, pcm []byte) {
	v.cancelResponse()
	respCtx, cancel := context.WithCancel(ctx)
	v.respCancel = cancel
	v.respDone = make(chan struct{})
	go func() {
		defer close(v.respDone)
		v.processUtterance(respCtx, pcm)
	}()
}

// cancelResponse cancels and waits for the in-flight response to finish.
func (v *voicePipeline) cancelResponse() {
	if v.respCancel != nil {
		v.respCancel()
		<-v.respDone
		v.respCancel = nil
		v.respDone = nil
	}
}

// processUtterance transcribes a completed utterance and drives the response.
func (v *voicePipeline) processUtterance(ctx context.Context, pcm []byte) {
	wav := audio.EncodeWAV(pcm, v.sampleRate)
	text, err := v.asr.Transcribe(ctx, wav)
	if err != nil {
		v.fail(ctx, err)
		return
	}
	v.writeEnv(ctx, Envelope{Type: FrameAsrResult, Data: AsrResultData{Text: text}})
	v.respond(ctx, text)
}

// respond takes a user text turn, drives the LLM, and synthesizes the reply
// for downlink playback. Shared by the ASR path and the text chat.send path.
func (v *voicePipeline) respond(ctx context.Context, userText string) {
	v.sess.AddMessage("user", userText)
	_ = v.store.SaveMessage("user", userText)
	conv := v.sess.BuildContext()
	system := v.constraint.SystemPrompt()
	if conv.Summary != "" {
		system += "\n\nConversation summary:\n" + conv.Summary
	}

	var response strings.Builder
	err := v.llm.StreamChat(ctx, system, toModelMessages(conv.Messages), func(delta string) error {
		response.WriteString(delta)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return v.writeEnv(ctx, Envelope{Type: FrameLLMDelta, Data: LLMDeltaData{Text: delta}})
	})
	if err != nil {
		v.fail(ctx, err)
		return
	}
	v.sess.AddMessage("assistant", response.String())
	_ = v.store.SaveMessage("assistant", response.String())
	v.writeEnv(ctx, Envelope{Type: FrameLLMEnd})

	if streamer, ok := v.tts.(model.StreamingTTS); ok {
		if err := v.streamTTS(ctx, streamer, response.String()); err != nil {
			v.fail(ctx, err)
		}
		return
	}
	audioData, err := v.tts.Synthesize(ctx, response.String())
	if err != nil {
		v.fail(ctx, err)
		return
	}
	if ctx.Err() != nil {
		return
	}
	pcm48k := audio.ResampleLinear(audioData, v.ttsSampleRate, audio.OpusSampleRate)
	if v.pcmMode {
		if err := v.writeBinary(ctx, pcm48k); err != nil {
			return
		}
		return
	}
	packets, err := v.encoder.Encode(pcm48k)
	if err != nil {
		v.fail(ctx, err)
		return
	}
	for _, packet := range packets {
		if ctx.Err() != nil {
			return
		}
		if err := v.writeBinary(ctx, packet); err != nil {
			return
		}
	}
}

// streamTTS incrementally resamples and Opus-encodes TTS audio chunks as they
// arrive from the provider, writing each 20ms packet to the downlink.
func (v *voicePipeline) streamTTS(ctx context.Context, streamer model.StreamingTTS, text string) error {
	resampler := audio.NewStreamResampler(v.ttsSampleRate, audio.OpusSampleRate)
	encoder, err := audio.NewOpusStreamEncoder()
	if err != nil {
		return err
	}
	writePackets := func(packets [][]byte) error {
		for _, packet := range packets {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := v.writeBinary(ctx, packet); err != nil {
				return err
			}
		}
		return nil
	}
	writePCM := func(pcm []byte) error {
		if len(pcm) == 0 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return v.writeBinary(ctx, pcm)
	}
	if err := streamer.StreamSynthesize(ctx, text, func(chunk []byte) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		pcm := resampler.Feed(chunk)
		if v.pcmMode {
			return writePCM(pcm)
		}
		packets, err := encoder.Feed(pcm)
		if err != nil {
			return err
		}
		return writePackets(packets)
	}); err != nil {
		return err
	}
	if v.pcmMode {
		return writePCM(resampler.Flush())
	}
	packets, err := encoder.Feed(resampler.Flush())
	if err != nil {
		return err
	}
	if err := writePackets(packets); err != nil {
		return err
	}
	packets, err = encoder.Flush()
	if err != nil {
		return err
	}
	return writePackets(packets)
}

// fail reports an error unless the context was cancelled by a barge-in.
func (v *voicePipeline) fail(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{Message: err.Error()}})
}

func (v *voicePipeline) writeEnv(ctx context.Context, env Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	return v.conn.Write(ctx, websocket.MessageText, data)
}

func (v *voicePipeline) writeBinary(ctx context.Context, data []byte) error {
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	return v.conn.Write(ctx, websocket.MessageBinary, data)
}
