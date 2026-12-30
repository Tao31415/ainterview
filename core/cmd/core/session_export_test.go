package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Tao31415/ainterview/core/internal/audio"
	"github.com/Tao31415/ainterview/core/internal/config"
	"github.com/Tao31415/ainterview/core/internal/interview"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

func exportRequest(t *testing.T, url, method, etag string, status int) ([]byte, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if etag != "" {
		req.Header.Set("If-Match", etag)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("export %s: %v, status %d (want %d)", method, err, res.StatusCode, status)
	}
	if status == 200 {
		if method == "GET" && (res.Header.Get("Content-Type") != "application/json" || res.Header.Get("ETag") == "") {
			t.Fatal("missing preview headers")
		}
		if method == "POST" && (res.Header.Get("Content-Type") != "application/zip" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment;") || res.ContentLength != int64(len(body))) {
			t.Fatal("missing download headers")
		}
	} else if bytes.HasPrefix(body, []byte("PK")) {
		t.Fatal("partial archive returned on failure")
	}
	return body, res.Header.Get("ETag")
}

func readExport(t *testing.T, url string) map[string][]byte {
	t.Helper()
	preview, tag := exportRequest(t, url, "GET", "", 200)
	data, _ := exportRequest(t, url, "POST", tag, 200)
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range z.File {
		if _, ok := out[f.Name]; ok || !(f.Name == "index.html" || f.Name == "manifest.json" || strings.HasPrefix(f.Name, "audio/") && strings.HasSuffix(f.Name, ".wav")) {
			t.Fatal("unexpected or duplicate entry")
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"private-marker", "other-session", "not-an-answer", "api_key", "credential", "unasked-topic", "practice_config", "model-marker"} {
			if bytes.Contains(b, []byte(secret)) {
				t.Fatalf("unrelated data in %s", f.Name)
			}
		}
		out[f.Name] = b
	}
	if !bytes.Equal(preview, out["manifest.json"]) || len(out["index.html"]) == 0 {
		t.Fatal("preview and archive differ")
	}
	return out
}

func exportFixture(t *testing.T) (string, *storage.Store) {
	t.Helper()
	dir := t.TempDir()
	s, err := storage.NewStore(dir+"/test.db", dir+"/audio")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return dir, s
}

func TestSessionExport(t *testing.T) {
	dir, s := exportFixture(t)
	id, err := s.StartSessionWithPracticeConfig(storage.PracticeConfig{ID: "default", Name: "model-marker", Persona: "private-marker", QuestionBank: []string{"unasked-topic"}})
	if err != nil {
		t.Fatal(err)
	}
	add := func(turn storage.Turn) int64 {
		t.Helper()
		mid, err := s.SaveTurn(id, turn, 0)
		if err != nil {
			t.Fatal(err)
		}
		return mid
	}
	question := func(text, kind string) {
		add(storage.Turn{Role: "assistant", Text: text, Source: "interviewer", Spans: []interview.Span{{Start: 0, End: utf8.RuneCountInString(text), Kind: kind}}})
	}
	voice := func(text string, pcm []byte, rate int) int64 {
		start, err := s.AppendAudio(pcm)
		if err != nil {
			t.Fatal(err)
		}
		return add(storage.Turn{Role: "user", Source: "voice", Text: text, Recording: &audio.Recording{SampleRate: rate, Start: start, End: start + int64(len(pcm)/2), CRC32: crc32.ChecksumIEEE(pcm)}})
	}
	question("第一题 🏔", "question")
	first := []byte{9, 1, 0, 0, 0, 0, 9, 1}
	second := []byte{8, 2, 7, 3}
	a := voice("重复文字", first, 16000)
	ignored := voice("not-an-answer", []byte{55, 56}, 16000)
	b := voice("重复文字", second, 24000)
	add(storage.Turn{Role: "user", Source: "text", Text: "文字补充 <em>原文</em> & 符号"})
	question("追问内容", "followup")
	last := add(storage.Turn{Role: "user", Source: "text", Text: "最后一段"})
	if err := s.RecordGap("recognition_failed"); err != nil {
		t.Fatal(err)
	}
	if err := s.EndSession(); err != nil {
		t.Fatal(err)
	}
	v := int64(0)
	if _, err := s.EditReview(id, storage.ReviewEdit{Action: "ignore", MessageID: ignored, Version: &v}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScore(storage.Score{SessionID: id, Overall: 0, Dimensions: []storage.DimensionScore{{Name: "细节", Score: 0}}}); err != nil {
		t.Fatal(err)
	}
	other, err := s.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	question("other-session", "question")
	voice("other-session", []byte("other-session!"), 16000)
	if err := s.EndSession(); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScore(storage.Score{SessionID: other, Overall: 99}); err != nil {
		t.Fatal(err)
	}
	active, err := s.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	cfg := config.Default()
	cfg.LLM.APIKey = "private-marker"
	cfg.LLM.Model = "model-marker"
	base, _ := contextCore(t, dir, cfg)
	path := func(sid string) string { return base + "/sessions/" + sid + "/export" }
	url := path(id)
	exportRequest(t, url, "PUT", "", 405)
	exportRequest(t, url, "POST", "", 428)
	exportRequest(t, path(active), "GET", "", 404)
	exportRequest(t, path("absent"), "GET", "", 404)
	_, tag := exportRequest(t, url, "GET", "", 200)
	exportRequest(t, path(other), "POST", tag, 412)
	exportRequest(t, url, "POST", "*", 412)
	entries := readExport(t, url)
	if len(entries) != 4 {
		t.Fatal("expected exactly two WAVs")
	}
	for mid, wav := range map[int64][]byte{a: audio.EncodeWAV(first, 16000), b: audio.EncodeWAV(second, 24000)} {
		if !bytes.Equal(entries[fmt.Sprintf("audio/%d.wav", mid)], wav) {
			t.Fatal("incorrect clip")
		}
	}
	html := string(entries["index.html"])
	for _, want := range []string{id, "第 1 题 · 面试题", "第一题 🏔", "第 2 题 · 追问", "追问内容", "文字补充 &lt;em&gt;原文&lt;/em&gt; &amp; 符号", "最后一段", "总分 0", "细节 · 0", "发言缺失", "已排除 1 段"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Count(html, "重复文字") != 2 || strings.Count(html, "<audio ") != 2 {
		t.Fatal("wrong repeated text mapping")
	}
	var data struct {
		Groups []struct {
			Answers []struct {
				MessageID int64 `json:"message_id"`
			}
		}
	}
	if json.Unmarshal(entries["manifest.json"], &data) != nil || len(data.Groups) != 2 || len(data.Groups[0].Answers) != 3 || len(data.Groups[1].Answers) != 1 || data.Groups[0].Answers[0].MessageID != a || data.Groups[0].Answers[1].MessageID != b || data.Groups[1].Answers[0].MessageID != last {
		t.Fatal("incorrect grouping")
	}
	reviewURL := base + "/sessions/" + id + "/review"
	req, err := http.NewRequestWithContext(t.Context(), "PUT", reviewURL, strings.NewReader(fmt.Sprintf(`{"action":"unassign","version":1,"message_id":%d}`, last)))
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
		t.Fatalf("review edit: %d", resp.StatusCode)
	}
	exportRequest(t, url, "POST", tag, 412)
	preview, tag := exportRequest(t, url, "GET", "", 200)
	if !bytes.Contains(preview, []byte("待确认发言")) {
		t.Fatal("lost pending answer")
	}
	file := dir + "/audio/" + id + ".pcm"
	if err := os.Truncate(file, int64(len(first)+2)); err != nil {
		t.Fatal(err)
	}
	exportRequest(t, url, "POST", tag, 412)
	clipped := readExport(t, url)
	if len(clipped) != 3 || !bytes.Contains(clipped["index.html"], []byte("录音范围无效")) {
		t.Fatal("did not isolate truncated clip")
	}
	if err := os.WriteFile(file, make([]byte, len(first)+2+len(second)), 0600); err != nil {
		t.Fatal(err)
	}
	replaced := readExport(t, url)
	if len(replaced) != 2 || !bytes.Contains(replaced["index.html"], []byte("校验失败")) {
		t.Fatal("included changed samples")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	missing := readExport(t, url)
	if len(missing) != 2 || !bytes.Contains(missing["index.html"], []byte("找不到录音文件")) || !bytes.Contains(missing["index.html"], []byte("总分 0")) {
		t.Fatal("lost text or score without audio")
	}
}

func TestSessionExportLegacy(t *testing.T) {
	dir, s := exportFixture(t)
	id, err := s.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendAudio([]byte{1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMessage("assistant", "原来的问题？"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMessage("user", "旧发言"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveTurn(id, storage.Turn{Role: "user", Source: "voice", Text: "无位置的语音"}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.EndSession(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	base, _ := contextCore(t, dir, config.Default())
	entries := readExport(t, base+"/sessions/"+id+"/export")
	page := string(entries["index.html"])
	if len(entries) != 2 || strings.Contains(page, "<audio ") || strings.Contains(page, "总分") || bytes.Contains(entries["manifest.json"], []byte("start_sample")) {
		t.Fatal("invented legacy data")
	}
	for _, want := range []string{"原来的问题？", "未标注题面", "本场没有已确认的面试题", "旧发言", "来源未知", "无位置的语音", "缺少可靠的录音位置", "暂无可用评分", "待确认发言"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %s", want)
		}
	}
}
