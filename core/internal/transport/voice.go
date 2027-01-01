package transport

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/model"
	"github.com/Tao31415/ainterview/core/internal/session"
)

// voicePipeline orchestrates the speech path for a single connection: uplink
// Opus packets are decoded to PCM, segmented by VAD, each completed utterance
// is transcribed by ASR, the transcript drives the LLM, and the reply is
// synthesized by TTS and encoded to Opus for downlink playback (ADR 0008,
// 0015, 0016, 0017).
type voicePipeline struct {
	trace         baselineStream
	display       displayedReply
	conn          *websocket.Conn
	writeMu       sync.Mutex
	checks        sync.Map // one in-flight check per provider on this connection
	vadConfig     config.VADConfig
	segmenter     *audio.Segmenter
	decoder       *audio.OpusDecoder
	sampleRate    int
	ttsSampleRate int
	asr           model.ASR
	llm           model.LLM
	tts           model.TTS
	*Conversation
	ownerID        string
	sessionID      string
	constraint     interview.Constraint
	pcmMode        bool
	framed         bool
	duplex         bool
	candidate      *onsetCandidate
	pcmUplink      *audio.StreamResampler
	partial        *input
	respCancel     context.CancelFunc
	readOnlyWarned bool
}

func newVoicePipeline(
	ownerID string,
	conn *websocket.Conn,
	asr model.ASR,
	tts model.TTS,
	llm model.LLM,
	conversation *Conversation,
	constraint interview.Constraint,
	vadCfg config.VADConfig,
	ttsSampleRate int,
	pcmMode bool,
) (*voicePipeline, error) {
	if ttsSampleRate <= 0 {
		ttsSampleRate = 24000
	}
	v := &voicePipeline{
		ownerID:       ownerID,
		conn:          conn,
		vadConfig:     vadCfg,
		sampleRate:    vadCfg.SampleRate,
		ttsSampleRate: ttsSampleRate,
		asr:           asr,
		tts:           tts,
		llm:           llm,
		Conversation:  conversation,
		constraint:    constraint,
		pcmMode:       pcmMode,
	}
	return v, v.resetInput()
}

// Decoder history, fractional PCM samples and unfinished speech belong to
// exactly one session, even when the WebSocket is reused.
func (v *voicePipeline) resetInput() error {
	v.trace = baselineStream{}
	v.candidate = nil
	v.partial = nil
	v.readOnlyWarned = false
	v.segmenter = audio.NewSegmenter(v.vadConfig)
	if v.pcmMode {
		v.pcmUplink = audio.NewStreamResampler(audio.OpusSampleRate, v.sampleRate)
		return nil
	}
	var err error
	v.decoder, err = audio.NewOpusDecoder(v.sampleRate)
	return err
}

// canWrite reports whether this connection is the sole controller of the
// active session. Idle, occupied and superseded connections cannot speak or
// end a session, and their audio is never decoded or persisted.
func (v *voicePipeline) canWrite() bool {
	return v.sessionID != "" && v.Conversation.isController(v.ownerID)
}

func (v *voicePipeline) readOnlyError(ctx context.Context, message string) {
	_ = v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{Kind: "readonly", Message: message}})
}

// feed decodes one uplink Opus packet (or accepts one 48kHz PCM fallback
// chunk), appends the decoded PCM to storage, feeds the segmenter, emits
// barge-in on speech onset, and starts a response when an utterance completes.
func (v *voicePipeline) feed(ctx context.Context, frame []byte) {
	if !v.canWrite() {
		if !v.readOnlyWarned {
			v.readOnlyWarned = true
			v.readOnlyError(ctx, "当前页面不能发言，请先开始会话或等待控制页释放。")
		}
		return
	}
	if v.openingBlocked() {
		return
	}
	var pcm []byte
	if v.pcmMode {
		pcm = v.pcmUplink.Feed(frame)
	} else {
		var err error
		pcm, err = v.decoder.Decode(frame)
		if err != nil {
			v.fail(ctx, v.sessionID, err)
			return
		}
	}
	if len(pcm) == 0 {
		return
	}
	v.mu.Lock()
	if v.store.SessionID() != v.sessionID {
		v.mu.Unlock()
		return
	}
	v.trace.beforeAppend()
	start, err := v.store.AppendAudio(pcm)
	v.mu.Unlock()
	if err != nil {
		log.Printf("transport: persist audio: %v", err)
	}
	onset, utterance := v.segmenter.Append(pcm, start)
	first := &v.trace
	if onset {
		v.trace.onset()
	}
	if v.duplex && onset && v.partial == nil && v.candidate == nil {
		if target := v.duckTarget(); target != nil {
			v.candidate = &onsetCandidate{first: v.trace}
			_ = v.writeEnv(ctx, Envelope{Type: FrameDuck, Data: target})
		}
	}
	if c := v.candidate; c != nil {
		samples := v.segmenter.VoicedSamples()
		if samples == 0 {
			v.dropCandidate()
			return
		}
		// The streaming PCM resampler may retain one sample between frames.
		if samples+1 < v.sampleRate*60/1000 {
			return
		}
		first, onset, v.candidate = &c.first, true, nil
	}
	if onset && (!v.duplex || v.partial == nil) {
		if v.partial == nil {
			v.partial = v.acceptInput(FrameAsrResult)
		}
		if v.partial != nil {
			v.trace.bind(&v.partial.trace, first)
			_ = v.writeEnv(v.partial.lifetime, Envelope{Type: FrameBargeIn, Data: SessionRef{SessionID: v.partial.sessionID}})
		}
	}
	if len(utterance.PCM) > 0 && v.partial != nil {
		v.trace.endpoint(v.partial.trace)
		v.transcribe(utterance)
	}
}

func (v *voicePipeline) transcribe(utterance audio.Utterance) {
	in := v.partial
	v.partial = nil
	go func() {
		recording := utterance.Recording
		text, err := v.asr.Transcribe(in.trace.context(in.lifetime, 0), audio.EncodeWAV(utterance.PCM, recording.SampleRate))
		in.trace.mark("recognized", 0)
		v.resolve(in, text, err, &recording)
	}()
}

func (v *voicePipeline) acceptInput(kind FrameType) *input {
	in := v.accept(v, kind)
	if in != nil {
		v.respCancel = in.cancelReply
	}
	return in
}

func (v *voicePipeline) disconnect() {
	v.transitions.Lock()
	v.recoverLostOpening()
	v.recoverSpeech()
	v.transitions.Unlock()
	if v.respCancel != nil {
		v.respCancel()
	}
	if v.partial != nil {
		// No more microphone frames can complete this reservation.
		v.resolve(v.partial, "", context.Canceled, nil)
	}
}

func (v *voicePipeline) chat(text string, textOnly bool) bool {
	in := v.acceptInput(FrameChatAccepted)
	if in == nil {
		return false
	}
	v.dropCandidate()
	in.textOnly = textOnly
	v.resolve(in, text, nil, nil)
	return true
}

func (v *voicePipeline) publish(in *input) {
	conv, err := v.commit(in.lifetime, in, "user", in.text, nil)
	if err != nil {
		v.fail(in.lifetime, in.sessionID, err)
		return
	}
	// A retake accepts consecutive voice and text answers to the same
	// question. Do not start an interviewer turn or reserve a playback ID.
	if opening := v.store.ActiveOpening(); opening != nil && opening.SingleQuestion {
		in.cancelReply()
	}
	var replyID uint32
	if v.framed && in.reply.Err() == nil {
		replyID = nextReplyID.Add(1)
	}
	in.trace.mark("published", replyID)
	if err := v.writeEnv(in.lifetime, Envelope{Type: in.kind, Data: TurnTextData{SessionID: in.sessionID, ReplyID: replyID, Text: in.text}}); err != nil {
		return
	}
	if in.reply.Err() == nil {
		// Capture the practice before releasing the transition lock. A reply
		// may outlive the session or overlap another start on this connection.
		constraint := v.constraint
		if practice := v.store.ActivePracticeConfig(); practice != nil {
			constraint = practice.Constraint()
		}
		sentence := v.store.ActivePlaybackMode() == "sentence"
		in.reply = in.trace.context(in.reply, replyID)
		go v.respond(in, conv, constraint, replyID, sentence)
	}
}

// Only the interviewer is interrupted by new input. The user's turn has
// already been committed independently of this reply.
func (v *voicePipeline) respond(in *input, conv session.Context, constraint interview.Constraint, replyID uint32, sentence bool) {
	ctx := in.reply
	// A framed speech task shares the reply lifetime after generation ends.
	// A new input, disconnect or finalization cancels it.
	if !v.framed || in.textOnly {
		defer in.cancelReply()
	}
	if ctx.Err() != nil {
		return
	}
	system, messages, err := conv.Prompt(constraint.SystemPrompt())
	if err != nil {
		system, messages, err = conv.Prompt(constraint.PlainPrompt())
	}
	if err != nil {
		v.budgetError(ctx, in.sessionID, "回答已保存。本场提示和回答无法同时放入上下文，未生成追问。可以继续补充，或结束后精简练习配置。")
		return
	}

	var response strings.Builder
	var split sentences
	var speech *replySpeech
	if v.framed && !in.textOnly {
		speech = v.beginSpeech(in, replyID, sentence)
		if speech == nil {
			return
		}
	}
	var markers interview.Markers
	started := false
	emit := func(delta string) error {
		if delta == "" {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		response.WriteString(delta)
		// Hold leading whitespace until the first visible text. Keep it in
		// valid replies so displayed offsets and question spans still match.
		if !started {
			if strings.TrimSpace(delta) == "" {
				return nil
			}
			started = true
			delta = response.String()
		}
		v.recordDelta(in, replyID, delta)
		if err := v.writeEnv(ctx, Envelope{Type: FrameLLMDelta, Data: TurnTextData{SessionID: in.sessionID, ReplyID: replyID, Text: delta}}); err != nil {
			return err
		}
		if speech != nil && sentence {
			v.enqueue(speech, split.push(delta, false), "", false)
		}
		return nil
	}
	err = v.llm.StreamChat(ctx, system, toModelMessages(messages), func(delta string) error { return emit(markers.Push(delta, false)) })
	if err == nil {
		err = emit(markers.Push("", true))
	}
	if !started {
		response.Reset()
		if err == nil {
			err = model.ErrEmptyReply
		}
	}
	if err != nil {
		v.abortSpeech(ctx, speech, response.String())
		v.replyFailure(ctx, in.sessionID, replyID, "llm", err)
		return
	}
	in.trace.mark("generated", replyID)
	_, err = v.commit(ctx, in, "assistant", response.String(), markers.Spans(response.String(), false))
	if err != nil {
		v.abortSpeech(ctx, speech, response.String())
		v.fail(ctx, in.sessionID, err)
		return
	}
	if err := v.writeEnv(ctx, Envelope{Type: FrameLLMEnd, Data: ReplyRef{SessionID: in.sessionID, ReplyID: replyID}}); err != nil {
		return
	}

	if in.textOnly {
		return
	}
	if speech != nil {
		tail := []string{response.String()}
		if sentence {
			tail = split.push("", true)
		}
		v.enqueue(speech, tail, response.String(), true)
		return
	}
	if err := v.synthesize(ctx, response.String(), v.writeBinary); err != nil {
		v.providerFailure(ctx, in.sessionID, "tts", err)
	}
}

type audioWriter func(context.Context, []byte) error

func (v *voicePipeline) synthesize(ctx context.Context, text string, write audioWriter) error {
	if streamer, ok := v.tts.(model.StreamingTTS); ok {
		return v.streamTTS(ctx, streamer, text, write)
	}
	data, err := v.tts.Synthesize(ctx, text)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	pcm := audio.ResampleLinear(data, v.ttsSampleRate, audio.OpusSampleRate)
	if len(pcm) == 0 {
		return nil
	}
	if v.pcmMode {
		return write(ctx, pcm)
	}
	encoder, err := audio.NewOpusEncoder()
	if err != nil {
		return err
	}
	packets, err := encoder.Encode(pcm)
	if err != nil {
		return err
	}
	for _, packet := range packets {
		if err := write(ctx, packet); err != nil {
			return err
		}
	}
	return nil
}

// streamTTS incrementally resamples and Opus-encodes TTS audio chunks as they
// arrive from the provider, writing each 20ms packet to the downlink.
func (v *voicePipeline) streamTTS(ctx context.Context, streamer model.StreamingTTS, text string, write audioWriter) error {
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
			if err := write(ctx, packet); err != nil {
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
		return write(ctx, pcm)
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

func (v *voicePipeline) fail(ctx context.Context, id string, err error) {
	_ = v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{SessionID: id, Message: err.Error()}})
}

// A local budget error must not invalidate provider readiness.
func (v *voicePipeline) budgetError(ctx context.Context, id, message string) {
	_ = v.writeEnv(ctx, Envelope{Type: FrameError, Data: ErrorPayload{SessionID: id, Kind: "context_budget", Message: message}})
}

// Never forward SDK errors verbatim. Explicitly invalidate a successful
// preflight if the selected service fails during a real turn.
func (v *voicePipeline) providerFailure(ctx context.Context, id, kind string, err error) {
	v.replyFailure(ctx, id, 0, kind, err)
}

func (v *voicePipeline) writeEnv(ctx context.Context, env Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return v.write(ctx, websocket.MessageText, data)
}

func (v *voicePipeline) writeBinary(ctx context.Context, data []byte) error {
	return v.write(ctx, websocket.MessageBinary, data)
}

// Cancelling a Write in progress closes the WebSocket. Check the turn under
// writeMu and let an already started frame finish before the next boundary.
func (v *voicePipeline) write(ctx context.Context, kind websocket.MessageType, data []byte) error {
	v.writeMu.Lock()
	defer v.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return v.conn.Write(writeCtx, kind, data)
}
