package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

type practiceAPI struct {
	store *storage.Store
}

type practiceConfigInput struct {
	Name         string                      `json:"name"`
	Persona      string                      `json:"persona"`
	Rubric       []interview.RubricDimension `json:"rubric"`
	QuestionBank []string                    `json:"question_bank"`
}

func (in practiceConfigInput) config() storage.PracticeConfig {
	return storage.PracticeConfig{
		Name:         strings.TrimSpace(in.Name),
		Persona:      in.Persona,
		Rubric:       in.Rubric,
		QuestionBank: in.QuestionBank,
	}
}

func decodePracticeInput(r *http.Request) (practiceConfigInput, error) {
	var in practiceConfigInput
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&in); err != nil {
		return in, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return in, errors.New("unexpected data after practice config")
	}
	return in, nil
}

func practiceWriteError(w http.ResponseWriter, err error) {
	if errors.Is(err, storage.ErrInvalidPractice) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Error(w, "练习配置保存失败，请检查本机存储后重试。", http.StatusInternalServerError)
}

func (a practiceAPI) handlePracticeConfigs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		configs, err := a.store.ListPracticeConfigs()
		if err != nil {
			http.Error(w, "无法读取练习配置", http.StatusInternalServerError)
			return
		}
		writeJSON(w, configs)
	case http.MethodPost:
		in, err := decodePracticeInput(r)
		if err != nil {
			http.Error(w, "练习配置格式有误", http.StatusBadRequest)
			return
		}
		created, err := a.store.CreatePracticeConfig(in.config())
		if err != nil {
			practiceWriteError(w, err)
			return
		}
		writeJSONStatus(w, created, http.StatusCreated)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a practiceAPI) handlePracticeConfig(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/practice-configs/")
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		p, ok, err := a.store.PracticeConfig(id)
		if err != nil {
			http.Error(w, "无法读取练习配置", http.StatusInternalServerError)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, p)
	case http.MethodPut:
		in, err := decodePracticeInput(r)
		if err != nil {
			http.Error(w, "练习配置格式有误", http.StatusBadRequest)
			return
		}
		updated, err := a.store.UpdatePracticeConfig(id, in.config())
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			practiceWriteError(w, err)
			return
		}
		writeJSON(w, updated)
	case http.MethodDelete:
		// Deletion is intentionally omitted from this slice. A later data
		// management slice will add an explicit confirmation boundary.
		http.Error(w, "练习配置暂不支持删除", http.StatusMethodNotAllowed)
	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func writeJSON(w http.ResponseWriter, value any) {
	writeJSONStatus(w, value, http.StatusOK)
}

func writeJSONStatus(w http.ResponseWriter, value any, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
