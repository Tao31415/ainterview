package main

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/Tao31415/ainterview/core/internal/storage"
)

func (a *coreApp) previewRerun(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	preview, err := a.conversation.PreviewRerun(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, "会话不存在或已删除。", http.StatusNotFound)
	case errors.Is(err, storage.ErrReviewActive), errors.Is(err, storage.ErrScoringBusy):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, storage.ErrNoAnswers):
		http.Error(w, "没有可评分的回答。", http.StatusUnprocessableEntity)
	case err != nil:
		http.Error(w, "无法读取评分条件，请重新核对。", http.StatusInternalServerError)
	case r.Context().Err() == nil:
		writeJSON(w, preview)
	}
}
