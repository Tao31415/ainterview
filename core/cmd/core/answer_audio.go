package main

import (
	"io"
	"net/http"
	"strconv"

	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

func answerAudioHandler(store *storage.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		mid, err := strconv.ParseInt(r.PathValue("mid"), 10, 64)
		if err != nil || mid <= 0 {
			http.NotFound(w, r)
			return
		}
		pcm, err := store.OpenAnswerAudio(r.PathValue("id"), mid)
		if err != nil {
			http.Error(w, "无法读取这段原声，请核对录音文件。", http.StatusNotFound)
			return
		}
		defer pcm.Close()
		header := audio.WAVHeader(uint32(pcm.Size()), pcm.SampleRate)
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Content-Length", strconv.FormatInt(int64(len(header))+pcm.Size(), 10))
		if _, err := w.Write(header); err == nil {
			_, _ = io.Copy(w, pcm)
		}
	}
}
