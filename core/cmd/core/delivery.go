package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Tao31415/ainterview/core/internal/analysis"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

func deliveryHandler(store *storage.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		m, err := store.ReviewMaterials(r.Context(), r.PathValue("id"))
		switch {
		case errors.Is(err, sql.ErrNoRows), errors.Is(err, storage.ErrReviewActive):
			http.Error(w, "找不到已结束的会话。", http.StatusNotFound)
			return
		case err != nil:
			http.Error(w, "无法读取本场资料。", http.StatusInternalServerError)
			return
		}
		result := analysis.MeasureDelivery(r.Context(), m)
		if r.Context().Err() != nil {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	}
}
