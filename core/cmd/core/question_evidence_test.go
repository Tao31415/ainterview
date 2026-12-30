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
	"time"

	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

func editEvidenceReview(t *testing.T, path string, change map[string]any) {
	t.Helper()
	raw, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "PUT", path+"/review", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("review edit: %d", res.StatusCode)
	}
}

func TestScoreEvidenceVersionsAndRejections(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	start := func() string {
		id, err := store.StartSession()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	turn := func(id, role, text, kind string) int64 {
		entry := storage.Turn{Role: role, Text: text, Source: "text"}
		if kind != "" {
			entry.Spans = []interview.Span{{Kind: kind, Start: 0, End: len([]rune(text))}}
		}
		mid, err := store.SaveTurn(id, entry, 0)
		if err != nil {
			t.Fatal(err)
		}
		return mid
	}
	end := func() {
		if err := store.EndSession(); err != nil {
			t.Fatal(err)
		}
	}
	const repeated = "本机即可用。"
	other := start()
	otherID := turn(other, "user", repeated, "")
	end()
	id := start()
	turn(id, "assistant", "第一题？", "question")
	one := turn(id, "user", "🙂"+repeated+"不联网。", "")
	turn(id, "user", "补充一。", "")
	interviewer := turn(id, "assistant", repeated, "followup")
	two := turn(id, "user", repeated, "")
	turn(id, "assistant", "没有作答？", "question")
	turn(id, "assistant", "可能是问题？", "candidate")
	pending := turn(id, "user", "暂未确认。", "")
	end()
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	// Hold the actual loopback model open so that review edits can race
	// the result deterministically. No table reads after the initial fixture.
	requests := make(chan evaluation, 1)
	replies := make(chan string, 1)
	done := make(chan struct{})
	defer close(done)
	service := scoringService(t, func(e evaluation) string {
		select {
		case requests <- e:
		case <-done:
			return "{}"
		}
		select {
		case r := <-replies:
			return r
		case <-done:
			return "{}"
		}
	})
	cfg := scoringConfig(service, "depth", "clarity")
	cfg.VAD, cfg.TTS = config.Default().VAD, config.Default().TTS
	base, stop := contextCore(t, dir, &cfg)
	send, read, disconnect := connectCore(t, base, id)
	path := func() string { return base + "/sessions/" + id }
	get := func() sessionDetailResponse {
		t.Helper()
		var v sessionDetailResponse
		if err := json.Unmarshal(request(t, "GET", path(), nil, 200), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	questions := get().Review.Questions
	first, second := questions[0].ID, questions[1].ID
	receive := func() evaluation {
		t.Helper()
		select {
		case e := <-requests:
			return e
		case <-time.After(3 * time.Second):
			t.Fatal("no evaluation request")
			return evaluation{}
		}
	}
	type object = map[string]any
	response := func(change func([]object) []object) string {
		rows := []object{
			{"session_id": id, "question_id": second, "name": "depth", "status": "scored", "score": 100, "message_id": two, "quote": repeated, "reason": "第二题理由", "suggestion": "举一个例子"},
			{"session_id": id, "question_id": first, "name": "clarity", "status": "insufficient_evidence", "reason": "缺少实例"},
			{"session_id": id, "question_id": second, "name": "clarity", "status": "not_applicable", "reason": "本题不考察"},
			{"session_id": id, "question_id": first, "name": "depth", "status": "scored", "score": 0, "message_id": one, "quote": repeated, "reason": "第一题理由", "suggestion": "<b>补一个指标</b>"},
		}
		if change != nil {
			rows = change(rows)
		}
		raw, err := json.Marshal(object{"overall": 84, "dimensions": []object{{"name": "depth", "score": 72}, {"name": "clarity", "score": 89}}, "evaluations": rows})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	send("score.rerun", nil)
	original := receive()
	_, index, ok := strings.Cut(original.Messages[0].Content, "## Question index\n")
	var input struct {
		ID        string `json:"session_id"`
		Questions []struct {
			ID      string `json:"question_id"`
			Answers []struct {
				ID   int64 `json:"message_id"`
				Turn int   `json:"turn"`
			} `json:"answers"`
		} `json:"questions"`
	}
	if !ok || json.Unmarshal([]byte(index), &input) != nil || input.ID != id || len(input.Questions) != 2 ||
		input.Questions[0].ID != first || len(input.Questions[0].Answers) != 2 || input.Questions[1].ID != second || len(input.Questions[1].Answers) != 1 ||
		input.Questions[0].Answers[0].ID != one || input.Questions[1].Answers[0].ID != two ||
		original.Messages[input.Questions[1].Answers[0].Turn].Content != repeated ||
		original.Messages[len(original.Messages)-1].Content != "暂未确认。" || strings.Contains(index, "可能是问题") {
		t.Fatal("incorrect question index or pending turn lost")
	}
	replies <- response(nil)
	read("score.result")
	saved := get().Reports
	if len(saved) != 1 || saved[0].Feedback == nil || saved[0].Feedback.PendingCount != 1 || len(saved[0].Feedback.Questions) != 4 {
		t.Fatal("missing feedback")
	}
	qs := saved[0].Feedback.Questions
	if len(qs[0].Dimensions) != 2 || len(qs[1].Dimensions) != 2 || qs[0].Dimensions[0].MessageID != one ||
		qs[1].Dimensions[0].MessageID != two || *qs[0].Dimensions[0].Score != 0 || *qs[1].Dimensions[0].Score != 100 ||
		qs[0].Dimensions[1].Score != nil || qs[1].Dimensions[1].Score != nil || qs[0].Dimensions[1].Status != "insufficient_evidence" ||
		qs[1].Dimensions[1].Status != "not_applicable" || qs[2].State != "unanswered" || qs[3].State != "pending_question" ||
		len(qs[2].Dimensions)+len(qs[3].Dimensions) != 0 {
		t.Fatal("wrong scope, order, status or score")
	}
	archive := readExport(t, path()+"/export")
	if !bytes.Contains(archive["index.html"], []byte("&lt;b&gt;补一个指标&lt;/b&gt;")) ||
		!bytes.Contains(archive["index.html"], []byte("depth · 0 分")) || !bytes.Contains(archive["index.html"], []byte("本题不考察")) {
		t.Fatal("offline evidence or true zero missing")
	}
	for _, bad := range []struct {
		field string
		value any
	}{
		{"session_id", other}, {"question_id", first}, {"question_id", questions[3].ID}, {"name", "unknown"},
		{"message_id", otherID}, {"message_id", one}, {"message_id", interviewer}, {"message_id", pending},
		{"message_id", nil}, {"quote", "虚构原句"}, {"quote", "  "}, {"quote", "。"}, {"quote", "本机即可用!"}, {"quote", "不联网。"},
		{"score", 101}, {"score", -1}, {"score", nil}, {"reason", "  "}, {"suggestion", ""}, {"status", "unsupported"},
		{"unexpected", "ignored?"},
	} {
		t.Run(bad.field, func(t *testing.T) {
			send("score.rerun", nil)
			receive()
			replies <- response(func(rows []object) []object { rows[0][bad.field] = bad.value; return rows })
			if e := read("error").Data; e.Kind != "scoring" || e.ID != id {
				t.Fatal("wrong scoring error")
			}
			if !reflect.DeepEqual(get().Reports, saved) || checkScoreView(t, base, id, "failed").Score.Overall != 84 {
				t.Fatal("invalid result replaced report")
			}
		})
	}
	for _, invalid := range []string{
		response(func(rows []object) []object { return rows[1:] }),
		response(func(rows []object) []object { rows[1] = rows[0]; return rows }),
		response(func(rows []object) []object { rows[1]["score"] = 0; return rows }),
		response(func(rows []object) []object { delete(rows[2], "reason"); return rows }),
		response(nil) + "{}",
		strings.Replace(response(nil), `"score":100`, `"score":101,"score":100`, 1),
		strings.Replace(response(nil), `"quote":`, `"QUOTE":"虚构","quote":`, 1),
		`{"overall":90,"dimensions":[{"name":"depth","score":50},{"name":"clarity","score":50}]}`,
	} {
		send("score.rerun", nil)
		receive()
		replies <- invalid
		read("error")
		if !reflect.DeepEqual(get().Reports, saved) {
			t.Fatal("partial report")
		}
	}
	send("score.rerun", nil)
	receive()
	editEvidenceReview(t, path(), object{"action": "ignore", "version": 0, "message_id": one})
	read("review.changed")
	replies <- response(func(rows []object) []object { rows[3]["quote"] = "虚构"; return rows })
	read("error")
	attempt := checkScoreView(t, base, id, "failed").Attempt
	disconnect()
	stop()
	base, _ = contextCore(t, dir, &cfg)
	send, read, _ = connectCore(t, base, id)
	send("score.retry", object{"session_id": id, "score_attempt": attempt})
	read("score.status")
	if !reflect.DeepEqual(receive(), original) {
		t.Fatal("retry used a later review")
	}
	replies <- response(nil)
	read("score.result")
	all := get().Reports
	if len(all) != 2 || !reflect.DeepEqual(all[1], saved[0]) || !reflect.DeepEqual(all[0].Feedback, all[1].Feedback) {
		t.Fatal("versions changed across retry")
	}
	archive = readExport(t, path()+"/export")
	for _, data := range archive {
		if bytes.Contains(data, []byte("第一题理由")) || bytes.Contains(data, []byte("不联网。")) || !bytes.Contains(data, []byte("已省略本版逐题评价")) {
			t.Fatal("excluded evidence leaked")
		}
	}
	send("score.rerun", nil)
	next := receive()
	for _, msg := range next.Messages {
		if strings.Contains(msg.Content, "不联网。") {
			t.Fatal("ignored answer resubmitted")
		}
	}
	replies <- response(nil)
	read("error")
	if !reflect.DeepEqual(get().Reports, all) {
		t.Fatal("ignored reference accepted")
	}
}

func TestScoreEvidencePendingAndIgnored(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveTurn(id, storage.Turn{Role: "assistant", Text: "为何？", Spans: []interview.Span{{Kind: "question", End: 3}}}, 0); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, text := range []string{"已确认。", "待确认。"} {
		mid, err := store.SaveTurn(id, storage.Turn{Role: "user", Source: "text", Text: text}, 0)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, mid)
	}
	if err := store.EndSession(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	calls := make(chan evaluation, 4)
	service := scoringService(t, func(e evaluation) string {
		calls <- e
		return `{"overall":86,"dimensions":[{"name":"depth","score":83}]}`
	})
	cfg := scoringConfig(service, "depth")
	cfg.VAD, cfg.TTS = config.Default().VAD, config.Default().TTS
	base, _ := contextCore(t, dir, &cfg)
	send, read, _ := connectCore(t, base, id)
	path := base + "/sessions/" + id
	edit := func(action string, version int, mid int64) {
		editEvidenceReview(t, path, map[string]any{"action": action, "version": version, "message_id": mid})
		read("review.changed")
	}
	edit("unassign", 0, ids[1])
	send("score.rerun", nil)
	read("score.result")
	got := <-calls
	if strings.Contains(got.Messages[0].Content, "## Question index") || len(got.Messages) != 4 {
		t.Fatal("partial assignment must retain both answers for aggregate scoring alone")
	}
	var v sessionDetailResponse
	if err := json.Unmarshal(request(t, "GET", path, nil, 200), &v); err != nil {
		t.Fatal(err)
	}
	f := v.Reports[0].Feedback
	if f.PendingCount != 1 || f.Questions[0].State != "pending_answer" || len(f.Questions[0].Dimensions) != 0 {
		t.Fatal("guessed partial assignment")
	}
	edit("ignore", 1, ids[0])
	edit("ignore", 2, ids[1])
	send("score.rerun", nil)
	if e := read("error").Data; e.Kind != "no_answers" || len(calls) != 0 {
		t.Fatal("scored ignored turns")
	}
	if checkScoreView(t, base, id, "success").Attempt != 1 {
		t.Fatal("empty input consumed an attempt")
	}
}

// A pre-evidence job has usable conditions, but no historical assignment.
// Freeze the first retry's review once and leave the previous report unknown.
func TestScoreEvidenceUpgradeFailedJob(t *testing.T) {
	dir := t.TempDir()
	var calls atomic.Int32
	service := scoringService(t, func(req evaluation) string {
		if len(req.Messages) != 3 || req.Messages[1].Content != "纯文字回答。" {
			t.Error("changed legacy input")
		}
		switch calls.Add(1) {
		case 1:
			return `{"overall":61}`
		case 2, 3:
			return `{}`
		default:
			return `{"overall":93}`
		}
	})
	cfg := scoringConfig(service)
	cfg.VAD, cfg.TTS = config.Default().VAD, config.Default().TTS
	base, stop := contextCore(t, dir, &cfg)
	send, read, disconnect := connectCore(t, base)
	id := finishPractice(t, send, read, "纯文字回答。")
	read("score.result")
	send("score.rerun", nil)
	read("error")
	disconnect()
	stop()
	db, err := sql.Open("sqlite", dir+"/test.db")
	if err != nil {
		t.Fatal(err)
	}
	// Reproduce the two JSON objects written by slice 37.
	if _, err = db.Exec(`UPDATE scoring_jobs SET conditions=json_remove(conditions,'$.scope');
	    UPDATE scores SET basis=json_remove(basis,'$.feedback');`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	base, stop = contextCore(t, dir, &cfg)
	send, read, disconnect = connectCore(t, base, id)
	path := base + "/sessions/" + id
	send("score.retry", map[string]any{"session_id": id, "score_attempt": 2})
	read("score.status")
	read("error")
	var before sessionDetailResponse
	if err := json.Unmarshal(request(t, "GET", path, nil, 200), &before); err != nil {
		t.Fatal(err)
	}
	if len(before.Reports) != 1 || before.Reports[0].Feedback != nil || before.Reports[0].Overall != 61 {
		t.Fatal("legacy report was rewritten")
	}
	editEvidenceReview(t, path, map[string]any{"action": "ignore", "version": 0, "message_id": before.Messages[0].ID})
	read("review.changed")
	disconnect()
	stop()
	base, _ = contextCore(t, dir, &cfg)
	send, read, _ = connectCore(t, base, id)
	send("score.retry", map[string]any{"session_id": id, "score_attempt": 3})
	read("score.status")
	read("score.result")
	var after sessionDetailResponse
	if err := json.Unmarshal(request(t, "GET", base+"/sessions/"+id, nil, 200), &after); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 4 || len(after.Reports) != 2 || !reflect.DeepEqual(after.Reports[1], before.Reports[0]) || after.Reports[0].Overall != 93 || after.Reports[0].Feedback == nil || after.Reports[0].Feedback.ReviewVersion != 0 || after.Reports[0].Feedback.PendingCount != 1 {
		t.Fatal("legacy retry did not freeze original scope")
	}
}
