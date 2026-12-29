package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
	"github.com/Tao31415/ainterview/core/internal/transport"
)

func TestPracticeConfigAPIAndSessionHistorySnapshot(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/db", dir+"/audio")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	app := &coreApp{
		configPath:   dir + "/config.yaml",
		conversation: transport.NewConversation(session.NewSession(0), store),
		cfg:          &config.Config{Interview: interview.Constraint{Persona: "旧默认"}},
	}
	if _, err := store.EnsurePracticeConfig(app.cfg.Interview); err != nil {
		t.Fatal(err)
	}
	h := app.routes(store)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	initial := get("/practice-configs")
	if initial.Code != http.StatusOK {
		t.Fatalf("initial list status = %d: %s", initial.Code, initial.Body.String())
	}
	var configs []storage.PracticeConfig
	if err := json.Unmarshal(initial.Body.Bytes(), &configs); err != nil || len(configs) != 1 || configs[0].Persona != "旧默认" {
		t.Fatalf("unexpected initial configs: %+v err=%v", configs, err)
	}

	body := `{"name":"后端岗位","persona":"甲面试官","rubric":[{"name":"深度","weight":1,"criteria":"深入"}],"question_bank":["第一题"]}`
	create := httptest.NewRecorder()
	h.ServeHTTP(create, httptest.NewRequest(http.MethodPost, "/practice-configs", strings.NewReader(body)))
	if create.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", create.Code, create.Body.String())
	}
	var created storage.PracticeConfig
	if err := json.Unmarshal(create.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode created config: %+v err=%v", created, err)
	}
	active, err := store.StartSessionWithPracticeConfig(created)
	if err != nil {
		t.Fatalf("start session: %v", err)
	}
	update := httptest.NewRecorder()
	h.ServeHTTP(update, httptest.NewRequest(http.MethodPut, "/practice-configs/"+created.ID, strings.NewReader(`{"name":"后端岗位改后","persona":"甲改后","rubric":[],"question_bank":["新题"]}`)))
	if update.Code != http.StatusOK {
		t.Fatalf("update status = %d: %s", update.Code, update.Body.String())
	}

	if err := store.EndSession(); err != nil {
		t.Fatalf("end session: %v", err)
	}
	detail := get("/sessions/" + active)
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `"name":"后端岗位"`) {
		t.Fatalf("history did not retain session snapshot: %d %s", detail.Code, detail.Body.String())
	}
}

func TestPracticeSaveFailureAndModelUpdateKeepOriginal(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	cfg := config.Default()
	cfg.Interview = interview.Constraint{Persona: "legacy"}
	if _, err := store.EnsurePracticeConfig(cfg.Interview); err != nil {
		t.Fatal(err)
	}
	app := &coreApp{configPath: dir + "/config.yaml", conversation: transport.NewConversation(session.NewSession(0), store), cfg: cfg}
	srv := httptest.NewServer(app.routes(store))
	t.Cleanup(srv.Close)
	path := srv.URL + "/practice-configs/default"
	edit := practiceConfigInput{Name: "original", Persona: "saved", QuestionBank: []string{"one"}}
	request(t, "PUT", path, edit, 200)
	before := request(t, "GET", path, nil, 200)
	request(t, "PUT", srv.URL+"/config", map[string]any{"vad": map[string]int{"threshold": 600}}, 200)
	if !bytes.Equal(before, request(t, "GET", path, nil, 200)) || app.currentConfig().Interview.Persona != "legacy" {
		t.Fatal("model save changed practice or erased legacy settings")
	}
	send, read, _ := connectCore(t, srv.URL)
	send("session.start", map[string]string{"practice_config_id": "default"})
	id := read("session.status").Data.ID
	db, err := sql.Open("sqlite", dir+"/db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	edit.Persona = "uncommitted"
	for _, target := range []struct{ method, url string }{{"PUT", path}, {"POST", srv.URL + "/practice-configs"}} {
		msg := request(t, target.method, target.url, edit, 500)
		if bytes.Contains(msg, []byte("SQLITE")) || bytes.Contains(msg, []byte("uncommitted")) {
			t.Fatal("storage details returned to client")
		}
	}
	if _, err := db.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, request(t, "GET", path, nil, 200)) {
		t.Fatal("failed write replaced valid practice")
	}
	var configs []storage.PracticeConfig
	if err := json.Unmarshal(request(t, "GET", srv.URL+"/practice-configs", nil, 200), &configs); err != nil || len(configs) != 1 {
		t.Fatal("failed create changed practice list")
	}
	request(t, "PUT", path, edit, 200)
	send("session.end", map[string]string{"session_id": id})
	read("session.idle")
	var detail sessionDetailResponse
	if err := json.Unmarshal(request(t, "GET", srv.URL+"/sessions/"+id, nil, 200), &detail); err != nil || detail.PracticeConfig == nil || detail.PracticeConfig.Persona != "saved" {
		t.Fatal("active session lost opening practice")
	}
}
