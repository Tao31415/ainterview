package transport

// The connection reader owns the candidate. It has no slot in pending and
// cannot interrupt generation, close an opening or reach scoring on its own.
type onsetCandidate struct {
	first baselineStream
}

func (v *voicePipeline) dropCandidate() {
	if v.candidate != nil {
		v.candidate = nil
		v.segmenter.Flush()
	}
}

// Bind attenuation to a specific player. A slow message cannot affect a
// different attempt, a later reply, or a replacement controller.
func (v *voicePipeline) duckTarget() map[string]any {
	v.transitions.Lock()
	defer v.transitions.Unlock()
	if t := v.openingTask; t != nil && t.owner == v && t.audible.Load() && t.current() {
		if o := v.store.ActiveOpening(); o != nil && o.Audio == "pending" {
			return map[string]any{"session_id": t.id, "playback_id": o.PlaybackID}
		}
	}
	if r := v.speech; r != nil && r.owner == v.ownerID && r.SessionID == v.sessionID && r.delivered > r.Confirmed {
		switch r.Result {
		case "sending", "sent", "waiting":
			return map[string]any{"session_id": r.SessionID, "reply_id": r.ReplyID, "attempt": r.Attempt}
		}
	}
	return nil
}
