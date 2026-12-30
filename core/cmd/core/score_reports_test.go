package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Decode the public shape separately from Core's internal storage types.
type publicReport struct {
	SessionID  string  `json:"session_id"`
	Version    int     `json:"version"`
	CreatedAt  int64   `json:"created_at"`
	Model      *string `json:"model"`
	Overall    float64 `json:"overall"`
	Answers    []int64 `json:"answer_message_ids"`
	Dimensions []struct {
		Name     string   `json:"name"`
		Score    float64  `json:"score"`
		Weight   *float64 `json:"weight"`
		Criteria *string  `json:"criteria"`
	} `json:"dimensions"`
}

func reportList(t *testing.T, raw []byte, id string, count int) []publicReport {
	t.Helper()
	var data struct {
		Reports []publicReport `json:"reports"`
		Score   *scoreResponse `json:"score"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	if data.Reports == nil || len(data.Reports) != count {
		t.Fatalf("got %d reports (absent=%v), want %d", len(data.Reports), data.Reports == nil, count)
	}
	if (count == 0) != (data.Score == nil) {
		t.Fatal("inconsistent latest score")
	}
	for i, r := range data.Reports {
		if r.SessionID != id || r.Version != count-i || r.CreatedAt <= 0 || r.Dimensions == nil {
			t.Fatal("unbound report, wrong version or missing time/dimensions")
		}
		if i == 0 && (data.Score.Overall != r.Overall ||
			data.Score.CreatedAt != r.CreatedAt ||
			data.Score.SessionID != r.SessionID ||
			len(data.Score.Dimensions) != len(r.Dimensions)) {
			t.Fatal("summary and report disagree")
		}
	}
	return data.Reports
}

func TestScoreReportsLegacyUpgrade(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", dir+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
 CREATE TABLE sessions(id TEXT PRIMARY KEY, started_at INTEGER, ended_at INTEGER);
 CREATE TABLE scores(id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, overall REAL, created_at INTEGER);
 CREATE TABLE dimension_scores(id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, name TEXT, score REAL);
 INSERT INTO sessions VALUES ('old',1,2),('other',3,4);
 INSERT INTO scores VALUES (41,'old',0,11),(49,'other',97,12);
 INSERT INTO dimension_scores VALUES (80,'old','depth',0),(82,'other','depth',99),(83,'old','clarity',25);`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	cfg := scoringConfig("http://127.0.0.1:1/v1", "depth")
	for range 3 {
		base, stop := contextCore(t, dir, &cfg)
		for range 2 {
			old := reportList(t, request(t, "GET", base+"/sessions/old", nil, 200), "old", 1)[0]
			if old.CreatedAt != 11 ||
				old.Overall != 0 ||
				old.Model != nil ||
				old.Answers != nil ||
				len(old.Dimensions) != 2 ||
				old.Dimensions[0].Score != 0 ||
				old.Dimensions[1].Score != 25 ||
				old.Dimensions[0].Weight != nil ||
				old.Dimensions[0].Criteria != nil {
				t.Fatal("legacy results changed or guessed")
			}
			other := reportList(t, request(t, "GET", base+"/sessions/other", nil, 200), "other", 1)[0]
			if len(other.Dimensions) != 1 || other.Dimensions[0].Score != 99 {
				t.Fatal("mixed legacy dimensions")
			}
			archive := readExport(t, base+"/sessions/old/export")
			reports := reportList(t, archive["manifest.json"], "old", 1)
			if !reflect.DeepEqual(reports[0], old) || !bytes.Contains(archive["index.html"], []byte("未知")) {
				t.Fatal("offline copy lost unknowns")
			}
		}
		stop()
	}
}

func TestScoreReportsAcrossAttempts(t *testing.T) {
	dir := t.TempDir()
	var calls atomic.Int32
	service := scoringService(t, func(req evaluation) string {
		n := calls.Add(1)
		if n == 1 {
			if req.Model != "original" || !strings.Contains(req.Messages[0].Content, "original criteria") {
				t.Error("wrong initial conditions")
			}
			return `{"overall":78,"dimensions":[{"name":"depth","score":73}]}`
		}
		if req.Model != "second" || !strings.Contains(req.Messages[0].Content, "new <b>criteria</b>") {
			t.Error("wrong rerun or retry conditions")
		}
		if n == 2 {
			return `{"overall":120}`
		}
		return `{"overall":93,"dimensions":[{"name":"clarity","score":100},{"name":"depth","score":0}]}`
	})
	cfg := scoringConfig(service, "depth")
	cfg.VAD, cfg.TTS = config.Default().VAD, config.Default().TTS
	base, stop := contextCore(t, dir, &cfg)
	send, read, closeSocket := connectCore(t, base)
	id := finishPractice(t, send, read, "first answer")
	read("score.result")
	reports := func(count int) []publicReport {
		t.Helper()
		return reportList(t, request(t, "GET", base+"/sessions/"+id, nil, 200), id, count)
	}
	first := reports(1)[0]
	if first.Overall != 78 ||
		first.Model == nil ||
		*first.Model != "original" ||
		len(first.Dimensions) != 1 ||
		first.Dimensions[0].Weight == nil ||
		*first.Dimensions[0].Weight != 1 ||
		first.Dimensions[0].Criteria == nil ||
		*first.Dimensions[0].Criteria != "original criteria" ||
		!reflect.DeepEqual(first.Answers, []int64{1}) {
		t.Fatal("missing automatic conditions or wrong submitted messages")
	}
	closeSocket()
	stop()
	second := scoringConfig(service, "depth", "clarity")
	second.VAD, second.TTS = cfg.VAD, cfg.TTS
	second.LLM.Model = "second"
	second.Interview.Rubric[0].Weight = 0.65
	second.Interview.Rubric[0].Criteria = "new <b>criteria</b>"
	second.Interview.Rubric[1].Weight = 0.35
	base, stop = contextCore(t, dir, &second)
	send, read, closeSocket = connectCore(t, base, id)
	// The v1 no-payload command uses the currently loaded rubric.
	send("score.rerun", nil)
	read("error")
	checkScoreView(t, base, id, "failed")
	if !reflect.DeepEqual(first, reports(1)[0]) {
		t.Fatal("failed scoring changed the report")
	}
	_, tag := exportRequest(t, base+"/sessions/"+id+"/export", "GET", "", 200)
	closeSocket()
	stop()
	base, stop = contextCore(t, dir, &cfg)
	send, read, closeSocket = connectCore(t, base, id)
	retry := map[string]any{"session_id": id, "score_attempt": 2}
	send("score.retry", retry)
	read("score.status")
	read("score.result")
	send("score.retry", retry)
	read("error")
	all := reports(2)
	if calls.Load() != 3 || !reflect.DeepEqual(first, all[1]) {
		t.Fatal("duplicated or changed earlier report")
	}
	last := all[0]
	if last.Overall != 93 ||
		last.Model == nil ||
		*last.Model != "second" ||
		len(last.Dimensions) != 2 ||
		last.Dimensions[0].Name != "depth" ||
		last.Dimensions[0].Score != 0 ||
		last.Dimensions[1].Score != 100 ||
		last.Dimensions[0].Weight == nil ||
		*last.Dimensions[0].Weight != 0.65 ||
		last.Dimensions[0].Criteria == nil ||
		*last.Dimensions[0].Criteria != "new <b>criteria</b>" ||
		!reflect.DeepEqual(last.Answers, first.Answers) {
		t.Fatal("retry did not retain actual model and rubric")
	}
	if checkScoreView(t, base, id, "success").Score.Overall != 93 {
		t.Fatal("summary did not pick latest successful version")
	}
	exportRequest(t, base+"/sessions/"+id+"/export", "POST", tag, 412)
	deleteSelection(t, base, id, "audio", 200)
	read("session.deleted")
	closeSocket()
	stop()
	base, _ = contextCore(t, dir, config.Default())
	if !reflect.DeepEqual(all, reports(2)) {
		t.Fatal("audio cleanup or restart changed reports")
	}
	archive := readExport(t, base+"/sessions/"+id+"/export")
	if !reflect.DeepEqual(all, reportList(t, archive["manifest.json"], id, 2)) {
		t.Fatal("export and detail disagree")
	}
	for _, b := range archive {
		for _, marker := range []string{"endpoint", "127.0.0.1", "<b>criteria</b>"} {
			if bytes.Contains(b, []byte(marker)) {
				t.Fatal("unexpected private or unescaped export data")
			}
		}
	}
	for _, s := range []string{"总分 78", "总分 93", "original criteria", "new &lt;b&gt;criteria&lt;/b&gt;", "second"} {
		if !bytes.Contains(archive["index.html"], []byte(s)) {
			t.Fatalf("offline page missing %q", s)
		}
	}
	deleteSelection(t, base, id, "session", 200)
	request(t, "GET", base+"/sessions/"+id, nil, 404)
	request(t, "GET", base+"/score", nil, 404)
	db, err := sql.Open("sqlite", dir+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM scores)+(SELECT COUNT(*) FROM dimension_scores)").Scan(&n); err != nil || n != 0 {
		t.Fatal("report data retained after deletion")
	}
}

// A post-v1 database may know the last successful conditions, or it may
// hold only an unrelated later attempt. Never infer one from the other.
func TestScoreReportsJobMigrationRollback(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", dir+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
 CREATE TABLE sessions(id TEXT PRIMARY KEY, started_at INTEGER, ended_at INTEGER);
 CREATE TABLE scores(id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, overall REAL, created_at INTEGER);
 CREATE TABLE dimension_scores(id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, name TEXT, score REAL);
 CREATE TABLE scoring_jobs(session_id TEXT PRIMARY KEY,status TEXT NOT NULL,attempt INTEGER NOT NULL,failure TEXT NOT NULL DEFAULT '',conditions TEXT NOT NULL);
 INSERT INTO sessions VALUES('known',1,2),('failed',3,4),('running',5,6),('partial',7,8);
 INSERT INTO scores(session_id,overall,created_at) SELECT id,84,ended_at FROM sessions;
 INSERT INTO dimension_scores(session_id,name,score) SELECT id,'depth',72 FROM sessions;
 INSERT INTO scoring_jobs(session_id,status,attempt,conditions) VALUES
 ('known','success',7,'{"model":"then","endpoint":"private-marker","rubric":[{"name":"depth","weight":0,"criteria":"then standard"}]}'),
 ('failed','failed',4,'{"model":"wrong","rubric":[{"name":"depth","weight":1}]}'),
 ('running','scoring',3,'{"model":"wrong","rubric":[{"name":"depth","weight":1}]}'),
 ('partial','success',2,'{"model":"partial","rubric":[{"name":"depth"}]}');
 CREATE TRIGGER interrupt_migration BEFORE UPDATE ON dimension_scores
 BEGIN SELECT RAISE(ABORT,'simulated migration failure'); END;`)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := storage.NewStore(dir+"/test.db", dir+"/audio"); err == nil {
		s.Close()
		t.Fatal("expected interrupted migration")
	} else if !strings.Contains(err.Error(), "simulated migration failure") {
		t.Fatal(err)
	}
	var changed int
	if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM pragma_table_info('scores') WHERE name IN ('basis','version'))
 + (SELECT COUNT(*) FROM pragma_table_info('dimension_scores') WHERE name='score_id')`).Scan(&changed); err != nil || changed != 0 {
		t.Fatal("partial version migration")
	}
	if _, err := db.Exec("DROP TRIGGER interrupt_migration"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		base, stop := contextCore(t, dir, config.Default())
		for _, id := range []string{"known", "failed", "running", "partial"} {
			raw := request(t, "GET", base+"/sessions/"+id, nil, 200)
			r := reportList(t, raw, id, 1)[0]
			if r.Answers != nil || len(r.Dimensions) != 1 || r.Overall != 84 || r.Dimensions[0].Score != 72 || bytes.Contains(raw, []byte("private-marker")) {
				t.Fatal("legacy evidence changed")
			}
			d := r.Dimensions[0]
			switch id {
			case "known":
				if r.Model == nil || *r.Model != "then" || d.Weight == nil || *d.Weight != 0 || d.Criteria == nil || *d.Criteria != "then standard" {
					t.Fatal("lost successful conditions")
				}
			case "partial":
				if r.Model == nil || *r.Model != "partial" || d.Weight != nil || d.Criteria != nil {
					t.Fatal("guessed missing fields")
				}
			default:
				if r.Model != nil || d.Weight != nil || d.Criteria != nil {
					t.Fatal("used unrelated job")
				}
			}
			readExport(t, base+"/sessions/"+id+"/export")
		}
		stop()
	}
}

// Editing review after success cannot rewrite the saved score input. The
// downloadable copy must respect the explicit exclusion all the same.
func TestScoreReportsExcludedInput(t *testing.T) {
	service := scoringService(t, func(evaluation) string { return `{"overall":0}` })
	base := serveCore(t, t.TempDir()+"/config.yaml")
	request(t, "PUT", base+"/config", scoringConfig(service), 200)
	send, read, _ := connectCore(t, base)
	id := finishPractice(t, send, read, "not-an-answer")
	read("score.result")
	path := base + "/sessions/" + id
	before := reportList(t, request(t, "GET", path, nil, 200), id, 1)[0]
	if len(before.Answers) != 1 || len(before.Dimensions) != 0 {
		t.Fatal("expected only one submitted answer")
	}
	body, err := json.Marshal(map[string]any{"version": 0, "action": "ignore", "message_id": before.Answers[0]})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "PUT", path+"/review", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("review: %d", resp.StatusCode)
	}
	after := reportList(t, request(t, "GET", path, nil, 200), id, 1)[0]
	if !reflect.DeepEqual(before, after) {
		t.Fatal("review rewrote historical report")
	}
	archive := readExport(t, path+"/export")
	r := reportList(t, archive["manifest.json"], id, 1)[0]
	if r.Answers == nil || len(r.Answers) != 0 || bytes.Contains(archive["index.html"], []byte("#answer-")) {
		t.Fatal("export points at excluded material")
	}
}

// A partial write must not consume a version. Conversely an independent
// success with identical numbers is a new report, not a duplicate command.
func TestScoreReportsAppendRollback(t *testing.T) {
	dir := t.TempDir()
	service := scoringService(t, func(evaluation) string { return `{"overall":82,"dimensions":[{"name":"depth","score":84}]}` })
	base := serveCoreInDir(t, dir+"/config.yaml", dir)
	request(t, "PUT", base+"/config", scoringConfig(service, "depth"), 200)
	send, read, _ := connectCore(t, base)
	id := finishPractice(t, send, read, "one answer")
	read("score.result")
	path := base + "/sessions/" + id
	first := reportList(t, request(t, "GET", path, nil, 200), id, 1)[0]
	_, tag := exportRequest(t, path+"/export", "GET", "", 200)
	db, err := sql.Open("sqlite", dir+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER reject_dimension BEFORE INSERT ON dimension_scores
 BEGIN SELECT RAISE(ABORT,'simulated dimension write failure'); END;`); err != nil {
		t.Fatal(err)
	}
	send("score.rerun", map[string]any{"session_id": id, "score_attempt": 1})
	read("score.status")
	read("error")
	if d := checkScoreView(t, base, id, "failed"); d.Attempt != 2 || d.Score.Overall != 82 {
		t.Fatal("failed append changed latest score")
	}
	if !reflect.DeepEqual(first, reportList(t, request(t, "GET", path, nil, 200), id, 1)[0]) {
		t.Fatal("partially saved report")
	}
	if _, err := db.Exec("DROP TRIGGER reject_dimension"); err != nil {
		t.Fatal(err)
	}
	send("score.retry", map[string]any{"session_id": id, "score_attempt": 2})
	read("score.status")
	read("score.result")
	all := reportList(t, request(t, "GET", path, nil, 200), id, 2)
	if !reflect.DeepEqual(first, all[1]) || !reflect.DeepEqual(all[0].Dimensions, first.Dimensions) || all[0].Overall != first.Overall {
		t.Fatal("lost independent success")
	}
	exportRequest(t, path+"/export", "POST", tag, 412)
}
