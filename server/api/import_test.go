package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

var tinyPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")

func TestImportAnalyzeAndCommit(t *testing.T) {
	srv, _ := newTestServer(t)

	// 先建一篇同名笔记，验证默认「自动加序号」
	st, _ := doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{"dir": "inbox", "title": "周会", "content": "旧笔记"})
	if st != 201 {
		t.Fatalf("seed note status = %d", st)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	addFile := func(field, name, rel string, data []byte) {
		fw, err := mw.CreateFormFile(field, name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(data)
		_ = mw.WriteField("paths", rel)
	}
	addFile("files", "周会.md", "周报/周会.md", []byte("---\ntitle: 周会\n---\n新版周会\n\n![图](a.png)\n"))
	addFile("files", "a.png", "周报/a.png", tinyPNG)
	addFile("files", "备忘.txt", "备忘.txt", []byte("备忘标题\n\n第一段"))
	addFile("files", "ignored.pdf", "ignored.pdf", []byte("%PDF"))
	_ = mw.Close()

	req, _ := http.NewRequest("POST", srv.URL+"/api/import/analyze", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("analyze status=%d body=%s", resp.StatusCode, raw)
	}
	var an struct {
		ID      string `json:"id"`
		Ignored int    `json:"ignored"`
		Items   []struct {
			Format string `json:"format"`
			Title  string `json:"title"`
			Dir    string `json:"dir"`
			Images int    `json:"images"`
			Status string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &an); err != nil {
		t.Fatalf("analyze json: %v (%s)", err, raw)
	}
	if an.ID == "" || len(an.Items) != 2 || an.Ignored != 1 {
		t.Fatalf("analyze = %+v", an)
	}

	code, out := doJSON(t, "POST", srv.URL+"/api/import/commit", map[string]any{
		"id": an.ID, "targetDir": "inbox", "conflict": "rename", "keepDirs": true, "keepMtime": true,
	})
	if code != 200 {
		t.Fatalf("commit status=%d body=%v", code, out)
	}
	sum := out["summary"].(map[string]any)
	if sum["imported"].(float64) != 2 || sum["skipped"].(float64) != 0 {
		t.Fatalf("summary = %v", sum)
	}
	results := out["results"].([]any)
	r0 := results[0].(map[string]any)
	if r0["title"] != "周会" {
		// 第一项是「周报/周会.md」按路径排序；它在 inbox/周报，根目录的「周会」不冲突
		t.Fatalf("r0 = %v", r0)
	}
	if r0["dir"] != "inbox/周报" {
		t.Fatalf("r0 dir = %v", r0["dir"])
	}
	id0 := r0["id"].(string)
	_, noteObj := doJSON(t, "GET", srv.URL+"/api/notes/"+id0, nil)
	note := mustJSON(t, noteObj)
	if !strings.Contains(note, "/attachments/") || strings.Contains(note, "zfook-asset") {
		t.Fatalf("image not resolved: %s", note)
	}

	// 同一会话不能重复提交
	code, _ = doJSON(t, "POST", srv.URL+"/api/import/commit", map[string]any{"id": an.ID, "targetDir": "inbox"})
	if code != http.StatusGone {
		t.Fatalf("second commit status = %d, want 410", code)
	}

	// 再次导入同名 → 自动加序号；skip 模式跳过
	an2 := analyzeOne(t, srv.URL, "周会.md", "周报/周会.md", "---\ntitle: 周会\n---\n再来一次")
	code, out = doJSON(t, "POST", srv.URL+"/api/import/commit", map[string]any{
		"id": an2, "targetDir": "inbox", "conflict": "rename", "keepDirs": true,
	})
	if code != 200 {
		t.Fatalf("commit2 = %d %v", code, out)
	}
	r := out["results"].([]any)[0].(map[string]any)
	if r["title"] != "周会 (2)" {
		t.Fatalf("rename title = %v", r["title"])
	}
	an3 := analyzeOne(t, srv.URL, "周会.md", "周报/周会.md", "---\ntitle: 周会\n---\n跳过")
	code, out = doJSON(t, "POST", srv.URL+"/api/import/commit", map[string]any{
		"id": an3, "targetDir": "inbox", "conflict": "skip", "keepDirs": true,
	})
	if code != 200 || out["summary"].(map[string]any)["skipped"].(float64) != 1 {
		t.Fatalf("skip = %d %v", code, out)
	}

	// 空文件/坏参数
	code, _ = doJSON(t, "POST", srv.URL+"/api/import/commit", map[string]any{"id": "nope", "targetDir": "inbox"})
	if code != http.StatusGone {
		t.Fatalf("unknown session = %d", code)
	}
}

func analyzeOne(t *testing.T, base, name, rel, content string) string {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("files", name)
	_, _ = fw.Write([]byte(content))
	_ = mw.WriteField("paths", rel)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", base+"/api/import/analyze", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var an struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &an); err != nil || an.ID == "" {
		t.Fatalf("analyze failed: %d %s", resp.StatusCode, raw)
	}
	return an.ID
}
