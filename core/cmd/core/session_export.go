package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Only this projection leaves Core. In particular there is no unrelated configuration,
// prompt, provider error, raw recording or path in the manifest.
type exportManifest struct {
	Reports   []reportResponse `json:"reports"`
	SessionID string           `json:"session_id"`
	StartedAt int64            `json:"started_at"`
	EndedAt   int64            `json:"ended_at"`
	Questions int              `json:"question_count"`
	Answers   int              `json:"answer_count"`
	Clips     int              `json:"clip_count"`
	Groups    []exportGroup    `json:"groups"`
	Unmarked  []string         `json:"unmarked,omitempty"`
	Score     *scoreResponse   `json:"score"`
	Notices   []string         `json:"notices"`
}

type exportGroup struct {
	Label   string         `json:"label"`
	Text    string         `json:"text"`
	Answers []exportAnswer `json:"answers"`
}

type exportAnswer struct {
	MessageID int64                `json:"message_id"`
	Source    string               `json:"source"`
	Text      string               `json:"text"`
	Note      string               `json:"note,omitempty"`
	File      string               `json:"file,omitempty"`
	Range     *storage.SampleRange `json:"range,omitempty"`
}

func newExport(ctx context.Context, m *storage.SessionMaterials) (*exportManifest, error) {
	out := &exportManifest{
		SessionID: m.ID, StartedAt: m.StartedAt, EndedAt: m.EndedAt,
		Groups: []exportGroup{}, Notices: []string{},
	}
	notice := func(s string) { out.Notices = append(out.Notices, s) }
	out.Score, out.Reports = reportResponses(m.Reports)
	if out.Score == nil {
		notice("暂无可用评分。")
	} else {
		switch m.ScoreStatus {
		case storage.ScoreFailed:
			notice("本次评分失败，保留上次有效成绩。")
		case storage.ScoreRunning:
			notice("正在重新评分，保留上次有效成绩。")
		}
	}
	for _, gap := range m.Missing {
		phase := "收尾时"
		if gap.BeforeEnd {
			phase = "练习中"
		}
		notice(fmt.Sprintf("%s第 %d 段发言缺失，未导出文字和原声。", phase, gap.Position))
	}

	groupByID := make(map[string]int)
	visibleQuestions := make(map[string]bool)
	for _, q := range m.Review.Questions {
		if q.State == "dismissed" {
			continue
		}
		visibleQuestions[q.ID] = true
		label := "待确认题面"
		if q.State == "active" {
			out.Questions++
			kind := "面试题"
			if q.Kind == "followup" {
				kind = "追问"
			}
			label = fmt.Sprintf("第 %d 题 · %s", out.Questions, kind)
			groupByID[q.ID] = len(out.Groups)
		}
		if q.Fragment {
			label += " · 中断片段"
		}
		out.Groups = append(out.Groups, exportGroup{Label: label, Text: q.Text, Answers: []exportAnswer{}})
	}
	if out.Questions == 0 {
		notice("本场没有已确认的面试题。")
	}
	texts := make(map[int64]string)
	for _, msg := range m.Messages {
		switch msg.Role {
		case "user":
			texts[msg.ID] = msg.Content
		case "assistant":
			// Early histories may lack all question annotations. Do not
			// promote the original turns to questions or revive dismissals.
			if len(m.Review.Questions) == 0 {
				out.Unmarked = append(out.Unmarked, msg.Content)
			}
		}
	}
	included := make(map[int64]bool)
	pending, ignored := -1, 0
	for _, a := range m.Review.Answers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if a.State == "ignored" {
			ignored++
			continue
		}
		text, ok := texts[a.MessageID]
		if !ok {
			return nil, storage.ErrReviewInvalid
		}
		i, assigned := groupByID[a.QuestionID]
		if !assigned || a.State != "assigned" {
			if pending == -1 {
				pending = len(out.Groups)
				out.Groups = append(out.Groups, exportGroup{Label: "待确认发言"})
			}
			i = pending
		}
		included[a.MessageID] = true
		answer := describeAnswer(m, a, text)
		if answer.File != "" {
			out.Clips++
		}
		out.Groups[i].Answers = append(out.Groups[i].Answers, answer)
		out.Answers++
	}
	// Do not reference excluded answers, even if they were sent to the
	// evaluator before a later review edit. Keep unknown distinct from empty.
	for i, r := range out.Reports {
		if r.AnswerMessageIDs == nil {
			continue
		}
		ids := make([]int64, 0, len(r.AnswerMessageIDs))
		for _, id := range r.AnswerMessageIDs {
			if included[id] {
				ids = append(ids, id)
			}
		}
		out.Reports[i].AnswerMessageIDs = ids
		if r.Feedback == nil {
			continue
		}
		// Even a different dimension's free-form explanation can echo an
		// excluded turn. Withhold this version's whole commentary in that
		// case, without changing the local report or other versions.
		excluded := len(ids) != len(r.AnswerMessageIDs)
		for _, q := range r.Feedback.Questions {
			if !visibleQuestions[q.ID] {
				excluded = true
			}
		}
		if excluded {
			out.Reports[i].Feedback = nil
			notice(fmt.Sprintf("第 %d 版涉及已排除的发言或题面，已省略本版逐题评价。", r.Version))
		} else if r.Feedback.ReviewVersion != m.Review.Version {
			notice(fmt.Sprintf("第 %d 版保留评分时的题目归属，原句链接按发言编号指向当前复盘。", r.Version))
		}
	}
	if ignored != 0 {
		notice(fmt.Sprintf("已排除 %d 段标为非回答的发言及原声。", ignored))
	}
	if m.RecordingDeleted {
		notice("本场录音已删除，仅导出可用的文字和成绩。")
	} else if out.Clips == 0 {
		notice("本场没有可导出的原声。")
	}
	return out, nil
}

func describeAnswer(m *storage.SessionMaterials, a storage.Answer, text string) exportAnswer {
	answer := exportAnswer{MessageID: a.MessageID, Text: text}
	switch a.Source {
	case "text":
		answer.Source = "文字补充"
	case "voice":
		answer.Source = "语音转录"
		span, status := m.VerifiedRecording(a.MessageID)
		switch status {
		case "ready":
			answer.Range = span
			answer.File = fmt.Sprintf("audio/%d.wav", a.MessageID)
		case "deleted":
			answer.Note = "录音已删除，无法回听。"
		case "unlocated":
			answer.Note = "缺少可靠的录音位置，未导出原声。"
		case "incomplete":
			answer.Note = "录音未完整保存，未导出原声。"
		case "missing":
			answer.Note = "找不到录音文件，未导出原声。"
		case "invalid_range":
			answer.Note = "录音范围无效，未导出原声。"
		default:
			answer.Note = "录音无法读取或校验失败，未导出原声。"
		}
	default:
		answer.Source = "来源未知"
		answer.Note = "旧记录未区分语音和文字，未导出原声。"
	}
	return answer
}

//go:embed session_export.html
var exportPage string

var offlinePage = template.Must(template.New("review").Funcs(template.FuncMap{
	"date": func(ms int64) string { return time.UnixMilli(ms).Format("2006-01-02 15:04:05 -07:00") },
	"duration": func(s *storage.SampleRange) string {
		return fmt.Sprintf("%.2f", float64(s.End-s.Start)/float64(s.SampleRate))
	},
}).Parse(exportPage))

func (e *exportManifest) archive(ctx context.Context, dst io.Writer, m *storage.SessionMaterials, manifest []byte) error {
	z := zip.NewWriter(dst)
	index, err := z.Create("index.html")
	if err != nil {
		return err
	}
	if err := offlinePage.Execute(index, e); err != nil {
		return err
	}
	meta, err := z.Create("manifest.json")
	if err != nil {
		return err
	}
	if _, err := meta.Write(manifest); err != nil {
		return err
	}
	for _, g := range e.Groups {
		for _, answer := range g.Answers {
			if answer.File == "" {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			clip, err := z.CreateHeader(&zip.FileHeader{Name: answer.File, Method: zip.Store})
			if err != nil {
				return err
			}
			if err := m.CopyWAV(clip, answer.MessageID); err != nil {
				return err
			}
		}
	}
	return z.Close()
}

func sessionExportHandler(store *storage.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		switch r.Method {
		case http.MethodGet:
		case http.MethodPost:
			if r.Header.Get("If-Match") == "" {
				http.Error(w, "请先核对导出内容。", http.StatusPreconditionRequired)
				return
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		m, err := store.ExportMaterials(r.Context(), r.PathValue("id"))
		switch {
		case errors.Is(err, sql.ErrNoRows), errors.Is(err, storage.ErrReviewActive):
			http.Error(w, "找不到已结束的会话。", http.StatusNotFound)
			return
		case err != nil:
			http.Error(w, "无法读取本场资料。", http.StatusInternalServerError)
			return
		}
		plan, err := newExport(r.Context(), m)
		if err != nil {
			http.Error(w, "无法核对本场资料。", http.StatusInternalServerError)
			return
		}
		manifest, err := json.Marshal(plan)
		if err != nil {
			http.Error(w, "无法生成导出清单。", http.StatusInternalServerError)
			return
		}
		tag := fmt.Sprintf(`"%x"`, sha256.Sum256(manifest))
		if r.Method == http.MethodGet {
			w.Header().Set("ETag", tag)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(manifest)
			return
		}
		if r.Header.Get("If-Match") != tag {
			http.Error(w, "资料已变化，请重新核对。", http.StatusPreconditionFailed)
			return
		}
		downloadExport(w, r, plan, m, manifest)
	}
}

// Do not send a success status or partial download until every clip and the
// zip directory have been written. Unlink the private scratch file early on
// platforms that support it, and always close it when the request ends.
func downloadExport(w http.ResponseWriter, r *http.Request, plan *exportManifest, m *storage.SessionMaterials, manifest []byte) {
	f, err := os.CreateTemp("", "ainterview-export-*")
	if err != nil {
		http.Error(w, "无法创建临时文件。", http.StatusInternalServerError)
		return
	}
	if os.Remove(f.Name()) != nil {
		defer os.Remove(f.Name())
	}
	defer f.Close()
	if err := plan.archive(r.Context(), f, m, manifest); err != nil {
		if errors.Is(err, storage.ErrRecordingChanged) {
			http.Error(w, "录音已变化，请重新核对。", http.StatusPreconditionFailed)
		} else {
			http.Error(w, "无法写入导出文件。", http.StatusInternalServerError)
		}
		return
	}
	size, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		http.Error(w, "无法读取导出文件。", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="ainterview-%d.zip"`, m.StartedAt))
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, _ = io.Copy(w, io.NewSectionReader(f, 0, size))
}
