package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"io"
	"net/http"
	"strings"
)

// Edits are scoped to the selected ended session. No operation implicitly
// selects the most recent session or takes control of an active interview.
func reviewHandler(store *storage.Store, notify func(string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.Header().Set("Allow", "PUT")
			http.Error(w, "method not allowed", 405)
			return
		}
		if strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/json" {
			http.Error(w, "需要 JSON", 415)
			return
		}
		id := r.PathValue("id")
		var e storage.ReviewEdit
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&e) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "复盘操作格式有误", 400)
			return
		}
		review, err := store.EditReview(id, e)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, storage.ErrReviewInvalid):
			http.Error(w, err.Error(), 400)
		case errors.Is(err, storage.ErrReviewConflict), errors.Is(err, storage.ErrReviewActive):
			http.Error(w, err.Error(), 409)
		case err != nil:
			http.Error(w, "复盘保存失败，请检查本机存储后重试", 500)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(review)
			notify(id)
		}
	}
}
