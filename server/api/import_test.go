package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tt22yui/zfook/importer"
	"github.com/tt22yui/zfook/store"
)

var tinyPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")

// importUpload 是一个要上传的文件。
type importUpload struct {
	rel  string
	data []byte
}

// jobView 是 GET /api/import/jobs/{id} 的结构（测试里只取关心的字段）。
type jobView struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Phase    string `json:"phase"`
	Error    string `json:"error"`
	Undone   bool   `json:"undone"`
	Progress struct {
		Done    int    `json:"done"`
		Total   int    `json:"total"`
		Current string `json:"current"`
		Message string `json:"message"`
	} `json:"progress"`
	Options struct {
		TargetDir string `json:"targetDir"`
		Conflict  string `json:"conflict"`
		KeepDirs  bool   `json:"keepDirs"`
		KeepMtime bool   `json:"keepMtime"`
	} `json:"options"`
	Summary struct {
		Imported int `json:"imported"`
		Skipped  int `json:"skipped"`
		Failed   int `json:"failed"`
	} `json:"summary"`
	Results []struct {
		Index  int    `json:"index"`
		ID     string `json:"id"`
		Status string `json:"status"`
		Title  string `json:"title"`
		Dir    string `json:"dir"`
		Images int    `json:"images"`
		Reason string `json:"reason"`
	} `json:"results"`
}

// postImportJob 按前端约定的字段顺序上传：每个文件先 paths 再 files，最后是选项字段。
func postImportJob(t *testing.T, base string, files []importUpload, opts map[string]string) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files {
		if err := mw.WriteField("paths", f.rel); err != nil {
			t.Fatal(err)
		}
		fw, err := mw.CreateFormFile("files", filepath.Base(f.rel))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(f.data); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range opts {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", base+"/api/import/jobs", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

// getJob 读取任务状态。
func getJob(t *testing.T, base, id string) (int, jobView) {
	t.Helper()
	resp, err := http.Get(base + "/api/import/jobs/" + id)
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var jv jobView
	_ = json.Unmarshal(raw, &jv)
	return resp.StatusCode, jv
}

// waitJob 轮询直到任务进入终态。
func waitJob(t *testing.T, base, id string) jobView {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		code, jv := getJob(t, base, id)
		if code != 200 {
			t.Fatalf("get job %s status = %d", id, code)
		}
		switch jv.Status {
		case "done", "failed", "cancelled":
			return jv
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s not finished in 30s (status=%s phase=%s)", id, jv.Status, jv.Phase)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// startJob 上传并等待任务完成。
func startJob(t *testing.T, base string, files []importUpload, opts map[string]string) jobView {
	t.Helper()
	code, out := postImportJob(t, base, files, opts)
	if code != http.StatusCreated {
		t.Fatalf("upload status = %d body=%v", code, out)
	}
	id, _ := out["id"].(string)
	if id == "" {
		t.Fatalf("upload response has no id: %v", out)
	}
	return waitJob(t, base, id)
}

func findResult(jv jobView, title string) (int, string, string, int) {
	for _, r := range jv.Results {
		if r.Title == title {
			return r.Index, r.ID, r.Dir, r.Images
		}
	}
	return -1, "", "", 0
}

// importDirCount 统计 .imports 下还剩几个任务目录（清理是否干净）。
func importDirCount(t *testing.T, st *store.Store) int {
	t.Helper()
	entries, err := os.ReadDir(st.ImportsRoot())
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() {
			n++
		}
	}
	return n
}

func TestImportJobFullFlow(t *testing.T) {
	srv, st := newTestServer(t)
	md := "---\ntitle: 周会\ntags: [导入, 周报]\ncreated: 2024-05-01T10:00:00+08:00\nupdated: 2024-05-02T11:00:00+08:00\n---\n新版周会\n\n![图](a.png)\n"
	jv := startJob(t, srv.URL, []importUpload{
		{rel: "周报/周会.md", data: []byte(md)},
		{rel: "周报/a.png", data: tinyPNG},
		{rel: "备忘.txt", data: []byte("备忘标题\n\n第一段")},
		{rel: "ignored.pdf", data: []byte("%PDF")},
		{rel: ".obsidian/app.json", data: []byte("{}")},
	}, map[string]string{
		"targetDir": "root/inbox", "conflict": "rename", "keepDirs": "1", "keepMtime": "1",
	})
	if jv.Status != "done" {
		t.Fatalf("job = %+v", jv)
	}
	if jv.Summary.Imported != 2 || jv.Summary.Skipped != 0 || jv.Summary.Failed != 0 {
		t.Fatalf("summary = %+v results=%+v", jv.Summary, jv.Results)
	}

	// 解析产物 / 上传原件在任务结束后必须清理掉，只留 job.json
	jobDir := filepath.Join(st.ImportsRoot(), jv.ID)
	for _, sub := range []string{"inputs", "parsed"} {
		if _, err := os.Stat(filepath.Join(jobDir, sub)); !os.IsNotExist(err) {
			t.Fatalf("%s/ still exists after done (err=%v)", sub, err)
		}
	}
	if _, err := os.Stat(filepath.Join(jobDir, "job.json")); err != nil {
		t.Fatalf("job.json missing: %v", err)
	}

	_, id, dir, images := findResult(jv, "周会")
	if id == "" || dir != "root/inbox/周报" || images != 1 {
		t.Fatalf("result = id=%q dir=%q images=%d (all=%+v)", id, dir, images, jv.Results)
	}
	code, noteObj := doJSON(t, "GET", srv.URL+"/api/notes/"+id, nil)
	if code != 200 {
		t.Fatalf("get note = %d", code)
	}
	note := mustJSON(t, noteObj)
	if !strings.Contains(note, "/attachments/") || strings.Contains(note, "zfook-asset") {
		t.Fatalf("image not resolved: %s", note)
	}
	if !strings.Contains(note, "导入") || !strings.Contains(note, "周报") {
		t.Fatalf("tags lost: %s", note)
	}

	// txt 也进了 inbox
	if _, tid, tdir, _ := findResult(jv, "备忘标题"); tid == "" || tdir != "root/inbox" {
		t.Fatalf("txt result missing: %+v", jv.Results)
	}

	// 任务列表：最近任务有它，active=1 没有
	code, list := doJSON(t, "GET", srv.URL+"/api/import/jobs", nil)
	if code != 200 || !strings.Contains(mustJSON(t, list), jv.ID) {
		t.Fatalf("list = %d %v", code, list)
	}
	code, active := doJSON(t, "GET", srv.URL+"/api/import/jobs?active=1", nil)
	if code != 200 || strings.Contains(mustJSON(t, active), jv.ID) {
		t.Fatalf("active list = %d %v", code, active)
	}
}

func TestImportJobConflictRenameSkip(t *testing.T) {
	srv, _ := newTestServer(t)
	txt := []byte("导入测试TXT\n\n第一段")
	jv1 := startJob(t, srv.URL, []importUpload{{rel: "t.txt", data: txt}}, map[string]string{
		"targetDir": "root/inbox", "conflict": "rename",
	})
	if jv1.Summary.Imported != 1 {
		t.Fatalf("first import = %+v", jv1)
	}
	// skip：同名跳过
	jv2 := startJob(t, srv.URL, []importUpload{{rel: "t.txt", data: txt}}, map[string]string{
		"targetDir": "root/inbox", "conflict": "skip",
	})
	if jv2.Summary.Skipped != 1 || jv2.Summary.Imported != 0 {
		t.Fatalf("skip import = %+v", jv2)
	}
	if len(jv2.Results) != 1 || jv2.Results[0].Status != "skipped" || jv2.Results[0].Reason == "" {
		t.Fatalf("skip results = %+v", jv2.Results)
	}
	// rename：自动加序号
	jv3 := startJob(t, srv.URL, []importUpload{{rel: "t.txt", data: txt}}, map[string]string{
		"targetDir": "root/inbox", "conflict": "rename",
	})
	if _, id, _, _ := findResult(jv3, "导入测试TXT (2)"); id == "" {
		t.Fatalf("rename results = %+v", jv3.Results)
	}
}

func TestImportJobUndo(t *testing.T) {
	srv, _ := newTestServer(t)
	jv := startJob(t, srv.URL, []importUpload{
		{rel: "a.md", data: []byte("# 甲\n\n正文")},
		{rel: "b.md", data: []byte("# 乙\n\n正文")},
	}, map[string]string{"targetDir": "root/inbox", "conflict": "rename"})
	if jv.Summary.Imported != 2 {
		t.Fatalf("import = %+v", jv)
	}
	ids := []string{}
	for _, r := range jv.Results {
		if r.Status != "created" || r.ID == "" {
			t.Fatalf("result = %+v", r)
		}
		ids = append(ids, r.ID)
	}

	code, out := doJSON(t, "POST", srv.URL+"/api/import/jobs/"+jv.ID+"/undo", nil)
	if code != 200 || out["ok"] != true || out["trashed"].(float64) != 2 {
		t.Fatalf("undo = %d %v", code, out)
	}
	// 笔记进了回收站，普通读取拿不到
	for _, id := range ids {
		if c, _ := doJSON(t, "GET", srv.URL+"/api/notes/"+id, nil); c != 404 {
			t.Fatalf("note %s still readable: %d", id, c)
		}
	}
	trash := mustJSON(t, func() map[string]any { _, v := doJSON(t, "GET", srv.URL+"/api/trash", nil); return v }())
	for _, id := range ids {
		if !strings.Contains(trash, id) {
			t.Fatalf("note %s not in trash: %s", id, trash)
		}
	}
	// 已撤销再调：幂等
	code, out = doJSON(t, "POST", srv.URL+"/api/import/jobs/"+jv.ID+"/undo", nil)
	if code != 200 || out["trashed"].(float64) != 0 {
		t.Fatalf("second undo = %d %v", code, out)
	}
	_, jv2 := getJob(t, srv.URL, jv.ID)
	if !jv2.Undone {
		t.Fatalf("job.undone = false")
	}
}

func TestImportJobKeepDirsChinesePath(t *testing.T) {
	srv, _ := newTestServer(t)
	jv := startJob(t, srv.URL, []importUpload{
		{rel: "工作笔记/会议/周会.md", data: []byte("# 周会记录\n\n正文")},
	}, map[string]string{"targetDir": "root/notes", "conflict": "rename", "keepDirs": "1"})
	if jv.Summary.Imported != 1 {
		t.Fatalf("import = %+v", jv)
	}
	if _, _, dir, _ := findResult(jv, "周会记录"); dir != "root/notes/工作笔记/会议" {
		t.Fatalf("dir = %q, want notes/工作笔记/会议", dir)
	}
	// 不保留目录结构：直接落在目标目录
	jv2 := startJob(t, srv.URL, []importUpload{
		{rel: "工作笔记/会议/周会2.md", data: []byte("# 周会记录2\n\n正文")},
	}, map[string]string{"targetDir": "root/notes", "conflict": "rename", "keepDirs": "0"})
	if _, _, dir, _ := findResult(jv2, "周会记录2"); dir != "root/notes" {
		t.Fatalf("dir = %q, want notes", dir)
	}
}

// TestImportJobNoUsableItems 解析不出任何可导入条目时按失败结束（带原因），不要静默 done 0/0/0。
func TestImportJobNoUsableItems(t *testing.T) {
	srv, st := newTestServer(t)
	jv := startJob(t, srv.URL, []importUpload{
		{rel: "empty.md", data: []byte("   \n\n  ")},
	}, map[string]string{"targetDir": "root/inbox", "conflict": "rename"})
	if jv.Status != "failed" {
		t.Fatalf("status = %s, want failed (summary=%+v results=%+v)", jv.Status, jv.Summary, jv.Results)
	}
	if !strings.Contains(jv.Error, "没有解析出任何笔记") {
		t.Fatalf("error = %q", jv.Error)
	}
	// 逐条原因仍在 results 里，前端能展开看是哪几篇失败
	if len(jv.Results) != 1 || jv.Results[0].Status != "error" || jv.Results[0].Reason == "" {
		t.Fatalf("results = %+v", jv.Results)
	}
	// 终态同样清理残留
	jobDir := filepath.Join(st.ImportsRoot(), jv.ID)
	for _, sub := range []string{"inputs", "parsed"} {
		if _, err := os.Stat(filepath.Join(jobDir, sub)); !os.IsNotExist(err) {
			t.Fatalf("%s/ still exists (err=%v)", sub, err)
		}
	}
	// 这种任务撤销也是幂等空操作
	code, out := doJSON(t, "POST", srv.URL+"/api/import/jobs/"+jv.ID+"/undo", nil)
	if code != 200 || out["trashed"].(float64) != 0 {
		t.Fatalf("undo = %d %v", code, out)
	}
}

// TestImportJobIllegalPathsIgnored 带盘符 / 冒号的路径按「忽略并计数」处理，不能 500。
func TestImportJobIllegalPathsIgnored(t *testing.T) {
	srv, st := newTestServer(t)
	jv := startJob(t, srv.URL, []importUpload{
		{rel: "weird:name.md", data: []byte("# 非法冒号\n\n正文")},
		{rel: "C:/Users/x/note.md", data: []byte("# 非法盘符\n\n正文")},
		{rel: "ok.md", data: []byte("# 合法\n\n正文")},
	}, map[string]string{"targetDir": "root/inbox", "conflict": "rename"})
	if jv.Status != "done" || jv.Summary.Imported != 1 {
		t.Fatalf("job = %+v", jv)
	}
	if _, id, _, _ := findResult(jv, "合法"); id == "" {
		t.Fatalf("results = %+v", jv.Results)
	}
	// 非法路径的文件一个都不能落盘（也没有被当成笔记计数）
	entries, err := os.ReadDir(st.ImportsRoot())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("import dirs = %d, want 1", len(entries))
	}
}

// TestImportJobCorruptJobFileIsNotFound 损坏的 job.json 按「任务不存在」处理（前端会清记录回第 1 步），
// 不是永久 503 卡住轮询。
func TestImportJobCorruptJobFileIsNotFound(t *testing.T) {
	srv, st := newTestServer(t)
	id := "deadbeefdeadbeef"
	dir := filepath.Join(st.ImportsRoot(), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "job.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _ := getJob(t, srv.URL, id); code != 404 {
		t.Fatalf("corrupt job status = %d, want 404", code)
	}
}

// TestImportJobConcurrentReadsDuringImport 一边持续 GET job / 列表，一边跑多文件导入：
// job.json 的并发读写不能出现 404 / 列表漏项（Windows 上 rename 期间读者会撞共享冲突）。
func TestImportJobConcurrentReadsDuringImport(t *testing.T) {
	srv, _ := newTestServer(t)
	files := make([]importUpload, 0, 60)
	for i := 0; i < 60; i++ {
		name := fmt.Sprintf("n%02d.md", i)
		files = append(files, importUpload{rel: name, data: []byte("# 并发" + name + "\n\n正文")})
	}

	stop := make(chan struct{})
	var badReads, missedList int64
	var wg sync.WaitGroup
	var jobID atomic.Value
	jobID.Store("")

	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				id, _ := jobID.Load().(string)
				if id != "" {
					resp, err := http.Get(srv.URL + "/api/import/jobs/" + id)
					if err == nil {
						io.Copy(io.Discard, resp.Body)
						resp.Body.Close()
						if resp.StatusCode != 200 {
							atomic.AddInt64(&badReads, 1)
						}
					}
				}
				if resp, err := http.Get(srv.URL + "/api/import/jobs?active=1"); err == nil {
					raw, _ := io.ReadAll(resp.Body)
					resp.Body.Close()
					// 列表里曾经漏过正在跑的任务：只要任务还在 active 状态，列表就必须能列出它
					if id != "" && !strings.Contains(string(raw), id) {
						resp2, err2 := http.Get(srv.URL + "/api/import/jobs/" + id)
						if err2 == nil {
							body2, _ := io.ReadAll(resp2.Body)
							resp2.Body.Close()
							var cur jobView
							_ = json.Unmarshal(body2, &cur)
							if resp2.StatusCode == 200 && isActiveStatus(cur.Status) {
								atomic.AddInt64(&missedList, 1)
							}
						}
					}
				}
				time.Sleep(2 * time.Millisecond)
			}
		}()
	}

	code, out := postImportJob(t, srv.URL, files, map[string]string{
		"targetDir": "root/inbox", "conflict": "rename",
	})
	if code != http.StatusCreated {
		t.Fatalf("upload = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	jobID.Store(id)
	jv := waitJob(t, srv.URL, id)
	close(stop)
	wg.Wait()
	if jv.Status != "done" || jv.Summary.Imported != 60 {
		t.Fatalf("job = %s summary=%+v", jv.Status, jv.Summary)
	}
	if n := atomic.LoadInt64(&badReads); n != 0 {
		t.Fatalf("concurrent GET job 非 200 次数 = %d，want 0", n)
	}
	if n := atomic.LoadInt64(&missedList); n != 0 {
		t.Fatalf("active 列表漏掉运行中任务次数 = %d，want 0", n)
	}
}

func TestImportJobUploadLimitsAndCleanup(t *testing.T) {
	srv, st := newTestServer(t)

	// 只有不支持的文件 → 400，且不留任务目录
	code, out := postImportJob(t, srv.URL, []importUpload{{rel: "a.pdf", data: []byte("%PDF")}}, map[string]string{"targetDir": "root/inbox"})
	if code != http.StatusBadRequest {
		t.Fatalf("no valid file status = %d body=%v", code, out)
	}
	if n := importDirCount(t, st); n != 0 {
		t.Fatalf("leftover job dirs = %d", n)
	}

	// 什么也不传 → 400
	req, _ := http.NewRequest("POST", srv.URL+"/api/import/jobs", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("no body status = %d", resp.StatusCode)
	}

	// 单文件超限 → 413（临时调小上限，避免测试写 200MB）
	oldSingle, oldBody := maxImportSingleFile, maxImportBody
	maxImportSingleFile = 512
	maxImportBody = 1 << 20
	code, out = postImportJob(t, srv.URL, []importUpload{{rel: "big.md", data: bytes.Repeat([]byte("a"), 4096)}}, map[string]string{"targetDir": "root/inbox"})
	maxImportSingleFile, maxImportBody = oldSingle, oldBody
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("single file too large status = %d body=%v", code, out)
	}
	if n := importDirCount(t, st); n != 0 {
		t.Fatalf("leftover job dirs after 413 = %d", n)
	}

	// 总大小超限 → 413
	maxImportBody = 512
	code, out = postImportJob(t, srv.URL, []importUpload{
		{rel: "a.md", data: bytes.Repeat([]byte("a"), 4096)},
	}, map[string]string{"targetDir": "root/inbox"})
	maxImportBody = oldBody
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("body too large status = %d body=%v", code, out)
	}
	if n := importDirCount(t, st); n != 0 {
		t.Fatalf("leftover job dirs after body 413 = %d", n)
	}
}

func TestImportJobNotFoundAndInvalidID(t *testing.T) {
	srv, _ := newTestServer(t)
	if code, _ := getJob(t, srv.URL, "ffffffffffffffff"); code != 404 {
		t.Fatalf("unknown job status = %d", code)
	}
	if code, _ := doJSON(t, "GET", srv.URL+"/api/import/jobs/nope", nil); code != 400 {
		t.Fatalf("invalid id status = %d", code)
	}
	if code, _ := doJSON(t, "POST", srv.URL+"/api/import/jobs/nope/cancel", nil); code != 400 {
		t.Fatalf("invalid id cancel status = %d", code)
	}
	if code, _ := doJSON(t, "POST", srv.URL+"/api/import/jobs/ffffffffffffffff/undo", nil); code != 404 {
		t.Fatalf("unknown undo status = %d", code)
	}
	// 旧接口已下线
	if code, _ := doJSON(t, "POST", srv.URL+"/api/import/analyze", nil); code != 404 {
		t.Fatalf("old analyze endpoint status = %d", code)
	}
}

// TestImportCancelAndUndoStateMachine 直接驱动管理器，验证取消收尾与「未结束不能撤销」。
// 这里用独立的 store（不起 HTTP 服务），避免服务端的 worker 抢走任务。
func TestImportCancelAndUndoStateMachine(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	m := newImportManager(st)

	id := "0123456789abcdef"
	dir := m.jobDir(id)
	if err := os.MkdirAll(filepath.Join(dir, "inputs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inputs", "a.md"), []byte("# 甲\n\n正文"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	job := &importJob{
		ID: id, CreatedAt: now, UpdatedAt: now,
		Status: importStatusQueued, Phase: importStatusQueued,
		Options: importOptions{TargetDir: "root/inbox", Conflict: "rename", KeepDirs: true},
		Results: []importer.CommitResult{},
	}
	if err := saveImportJob(dir, job); err != nil {
		t.Fatal(err)
	}

	// 未结束的任务不能撤销
	if _, _, err := m.undoJob(id); err != errImportNotFinished {
		t.Fatalf("undo unfinished err = %v, want errImportNotFinished", err)
	}

	// 取消：还没被 worker 取走时先记标记，worker 起跑时直接收尾为 cancelled
	if _, err := m.cancelJob(id); err != nil {
		t.Fatalf("cancelJob: %v", err)
	}
	m.runJob(id)
	got, _, err := m.getJob(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != importStatusCancelled {
		t.Fatalf("status = %s, want cancelled", got.Status)
	}
	if _, err := os.Stat(filepath.Join(dir, "inputs")); !os.IsNotExist(err) {
		t.Fatalf("inputs not cleaned after cancel (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "job.json")); err != nil {
		t.Fatalf("job.json missing after cancel: %v", err)
	}
	// 已终态的任务再取消：原样返回
	if j, err := m.cancelJob(id); err != nil || j.Status != importStatusCancelled {
		t.Fatalf("cancel terminal = %+v err=%v", j, err)
	}
	// 已取消的任务（没有 created 结果）撤销：幂等返回 0
	if n, _, err := m.undoJob(id); err != nil || n != 0 {
		t.Fatalf("undo cancelled = %d err=%v", n, err)
	}
}

func TestImportResumeAfterRestart(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	m := newImportManager(st)

	// 模拟：解析已完成（parsed 在、inputs 已删），落盘阶段被杀，只写了第 0 篇的结果
	id := "abcdef0123456789"
	dir := m.jobDir(id)
	if err := os.MkdirAll(filepath.Join(dir, "parsed", "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "parsed", "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	items := []importer.ParsedItem{
		{Index: 0, Source: "a.md", Format: importer.FormatMD, Title: "甲", Status: "ok", NoteFile: "notes/0.md"},
		{Index: 1, Source: "b.md", Format: importer.FormatMD, Title: "乙", Status: "ok", NoteFile: "notes/1.md"},
	}
	if err := os.WriteFile(filepath.Join(dir, "parsed", "notes", "0.md"), []byte("# 甲\n\n正文"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "parsed", "notes", "1.md"), []byte("# 乙\n\n正文"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(items)
	if err := os.WriteFile(filepath.Join(dir, "parsed", importer.ItemsFileName), b, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	job := &importJob{
		ID: id, CreatedAt: now, UpdatedAt: now,
		Status: importStatusCommitting, Phase: importStatusCommitting,
		Options: importOptions{TargetDir: "root/inbox", Conflict: "rename", KeepDirs: true},
		Results: []importer.CommitResult{
			{Index: 0, ID: "already0", Status: "created", Title: "甲", Dir: "root/inbox"},
		},
	}
	if err := saveImportJob(dir, job); err != nil {
		t.Fatal(err)
	}

	m.runJob(id)
	got, _, err := m.getJob(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != importStatusDone {
		t.Fatalf("status = %s error=%q", got.Status, got.Error)
	}
	// index 0 不重复处理，只补 index 1
	if len(got.Results) != 2 || got.Results[0].ID != "already0" {
		t.Fatalf("results = %+v", got.Results)
	}
	if got.Results[1].Status != "created" || got.Results[1].Title != "乙" || got.Results[1].ID == "" {
		t.Fatalf("resumed result = %+v", got.Results[1])
	}
	if got.Summary.Imported != 2 {
		t.Fatalf("summary = %+v", got.Summary)
	}
	if _, err := os.Stat(filepath.Join(dir, "parsed")); !os.IsNotExist(err) {
		t.Fatalf("parsed not cleaned after resume: %v", err)
	}
}

// TestImportInterruptedWithoutInputs 缺少输入/解析产物时标记失败并清理残留。
func TestImportInterruptedWithoutInputs(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	m := newImportManager(st)

	id := "1111222233334444"
	dir := m.jobDir(id)
	if err := os.MkdirAll(filepath.Join(dir, "inputs"), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	job := &importJob{
		ID: id, CreatedAt: now, UpdatedAt: now,
		Status: importStatusParsing, Phase: importStatusParsing,
		Options: importOptions{TargetDir: "root/inbox", Conflict: "rename"},
		Results: []importer.CommitResult{},
	}
	if err := saveImportJob(dir, job); err != nil {
		t.Fatal(err)
	}
	// 解析阶段缺 inputs → 失败
	if err := os.RemoveAll(filepath.Join(dir, "inputs")); err != nil {
		t.Fatal(err)
	}
	m.runJob(id)
	got, _, err := m.getJob(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != importStatusFailed || got.Error == "" {
		t.Fatalf("got = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "inputs")); !os.IsNotExist(err) {
		t.Fatalf("inputs not cleaned: %v", err)
	}
}

// TestImportJobRootTarget 根目录导入（targetDir 为空或 "root"）：
// 带文件夹按相对路径在 root 下建目录，散文件进 root/导入；取消保留目录结构全部进 root/导入。
func TestImportJobRootTarget(t *testing.T) {
	srv, _ := newTestServer(t)
	jv := startJob(t, srv.URL, []importUpload{
		{rel: "导入资料/例会/周会.md", data: []byte("# 周会记录\n\n正文")},
		{rel: "散文件.txt", data: []byte("灵感碎片\n\n散文件正文")},
	}, map[string]string{"targetDir": "", "conflict": "rename", "keepDirs": "1"})
	if jv.Status != "done" || jv.Summary.Imported != 2 {
		t.Fatalf("job = %+v", jv)
	}
	if _, _, dir, _ := findResult(jv, "周会记录"); dir != "root/导入资料/例会" {
		t.Fatalf("周会记录 dir = %q, want root/导入资料/例会", dir)
	}
	if _, _, dir, _ := findResult(jv, "灵感碎片"); dir != "root/导入" {
		t.Fatalf("灵感碎片 dir = %q, want root/导入", dir)
	}
	_, tree := doJSON(t, "GET", srv.URL+"/api/tree", nil)
	rootNode, _ := tree["root"].(map[string]any)
	if rootNode == nil || rootNode["path"] != "root" || tree["roots"] != nil {
		t.Fatalf("tree = %v, want single root node", tree)
	}
	dirs, _ := rootNode["dirs"].([]any)
	var names []string
	for _, r := range dirs {
		m, _ := r.(map[string]any)
		p, _ := m["path"].(string)
		names = append(names, p)
	}
	if strings.Join(names, ",") != "root/导入资料,root/导入" {
		t.Fatalf("tree root dirs = %v, want root/导入资料,root/导入", names)
	}
	// 根级笔记为空（散文件不直接挂 root）
	if notes, _ := rootNode["notes"].([]any); len(notes) != 0 {
		t.Fatalf("root notes = %v, want empty", notes)
	}

	// 平铺：全部进顶层「导入」
	jv2 := startJob(t, srv.URL, []importUpload{
		{rel: "导入资料/例会/周会2.md", data: []byte("# 周会记录2\n\n正文")},
	}, map[string]string{"targetDir": "", "conflict": "rename", "keepDirs": "0"})
	if jv2.Status != "done" || jv2.Summary.Imported != 1 {
		t.Fatalf("flat job = %+v", jv2)
	}
	if _, _, dir, _ := findResult(jv2, "周会记录2"); dir != "root/导入" {
		t.Fatalf("flat dir = %q, want root/导入", dir)
	}
}
