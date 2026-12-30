package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

func comparisonHandler(store *storage.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		var choice *storage.ComparisonVersions
		switch r.Method {
		case http.MethodGet:
		case http.MethodPut:
			if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
				http.Error(w, "需要 JSON 版本选择。", http.StatusUnsupportedMediaType)
				return
			}
			choice = comparisonChoice(json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)))
			if choice == nil {
				http.Error(w, "请指定原场和重练的报告版本。", http.StatusBadRequest)
				return
			}
		default:
			w.Header().Set("Allow", "GET, PUT")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		pair, err := store.RetakeComparison(r.Context(), r.PathValue("id"), r.PathValue("source"), choice)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.Error(w, "找不到重练关联或选定的报告版本。", http.StatusNotFound)
		case errors.Is(err, storage.ErrReviewActive), errors.Is(err, storage.ErrNoComparisonReport):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			http.Error(w, "无法核对两次回答，请重新加载。", http.StatusInternalServerError)
		case r.Context().Err() == nil:
			writeJSON(w, analysis.CompareRetake(pair))
		}
	}
}

// Read exactly one positive version for each side. Reject duplicate keys,
// partial selections and any client-supplied scores or question text.
func comparisonChoice(dec *json.Decoder) *storage.ComparisonVersions {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	var choice storage.ComparisonVersions
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil
		}
		var n int
		if dec.Decode(&n) != nil || n < 1 {
			return nil
		}
		switch {
		case key == "source_version" && choice.Source == 0:
			choice.Source = n
		case key == "retake_version" && choice.Retake == 0:
			choice.Retake = n
		default:
			return nil
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') || dec.Decode(new(any)) != io.EOF || choice.Source == 0 || choice.Retake == 0 {
		return nil
	}
	return &choice
}
