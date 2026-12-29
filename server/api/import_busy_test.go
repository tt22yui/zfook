package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tt22yui/zfook/importer"
	"github.com/tt22yui/zfook/store"
)

// importBusyResponse 是 409 响应的结构（前端按 error.code / error.message 展示）。
type importBusyResponse struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// newImportUploadReq 构造一次 multipart 上传请求（不起 HTTP 服务，直接打到 handler）。
func newImportUploadReq(t *testing.T, files []importUpload, opts map[string]string) *http.Request {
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
	req, err := http.NewRequest("POST", "/api/import/jobs", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// seedImportJob 在 .imports 下写一个指定状态的任务（用于构造「已有后台任务」的场景）。
func seedImportJob(t *testing.T, m *importManager, id, status string) string {
	t.Helper()
	dir := m.jobDir(id)
	if err := os.MkdirAll(filepath.Join(dir, "inputs"), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	job := &importJob{
		ID:        id,
		CreatedAt: now,
		UpdatedAt: now,
		Status:    status,
		Phase:     status,
		Options:   importOptions{TargetDir: "root/inbox", Conflict: "rename", KeepDirs: true},
		Results:   []importer.CommitResult{},
	}
	if err := saveImportJob(dir, job); err != nil {
		t.Fatal(err)
	}
	return dir
}

// activeJobID 只在有排队 / 处理中的任务时才返回任务号（终态不算）。
func TestActiveJobID(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	m := newImportManager(st)

	if got := m.activeJobID(); got != "" {
		t.Fatalf("activeJobID() = %q, want empty", got)
	}

	dir := seedImportJob(t, m, "aaaaaaaaaaaaaaaa", importStatusQueued)
	if got := m.activeJobID(); got != "aaaaaaaaaaaaaaaa" {
		t.Fatalf("activeJobID() = %q, want aaaaaaaaaaaaaaaa", got)
	}

	// 解析 / 写入中同样算活跃
	for _, status := range []string{importStatusParsing, importStatusCommitting} {
		job, rerr := readImportJob(dir)
		if rerr != nil {
			t.Fatal(rerr)
		}
		job.Status, job.Phase = status, status
		if err := saveImportJob(dir, job); err != nil {
			t.Fatal(err)
		}
		if got := m.activeJobID(); got != "aaaaaaaaaaaaaaaa" {
			t.Fatalf("status=%s activeJobID() = %q, want aaaaaaaaaaaaaaaa", status, got)
		}
	}

	// 终态（done / failed / cancelled）都不再占用通道
	for _, status := range []string{importStatusDone, importStatusFailed, importStatusCancelled} {
		job, rerr := readImportJob(dir)
		if rerr != nil {
			t.Fatal(rerr)
		}
		job.Status, job.Phase = status, status
		if err := saveImportJob(dir, job); err != nil {
			t.Fatal(err)
		}
		if got := m.activeJobID(); got != "" {
			t.Fatalf("status=%s activeJobID() = %q, want empty", status, got)
		}
	}
}

// 服务端互斥：已有排队中的任务时 POST /api/import/jobs 返回 409 + import_busy，
// 且不会留下半截任务目录；任务结束后又能正常创建。
func TestImportCreateJobRejectsWhenBusy(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	m := newImportManager(st) // 故意不 start()：任务会一直留在 queued，结果可预测
	h := &handler{s: st, imports: m}

	dir := seedImportJob(t, m, "bbbbbbbbbbbbbbbb", importStatusQueued)
	before := importDirCount(t, st)

	rec := httptest.NewRecorder()
	h.importCreateJob(rec, newImportUploadReq(t,
		[]importUpload{{rel: "a.md", data: []byte("# 标题\n\n正文\n")}},
		map[string]string{"targetDir": "root/inbox"}))

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
	var out importBusyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode body: %v (%s)", err, rec.Body.String())
	}
	if out.Error.Code != "import_busy" {
		t.Fatalf("error.code = %q, want import_busy", out.Error.Code)
	}
	if out.Error.Message != importBusyMsg {
		t.Fatalf("error.message = %q, want %q", out.Error.Message, importBusyMsg)
	}
	if after := importDirCount(t, st); after != before {
		t.Fatalf("job dirs = %d, want %d（被拒的上传不能留下任务目录）", after, before)
	}

	// 任务进入终态（完成 / 取消）后应能重新发起
	job, rerr := readImportJob(dir)
	if rerr != nil {
		t.Fatal(rerr)
	}
	job.Status, job.Phase = importStatusCancelled, importStatusCancelled
	if err := saveImportJob(dir, job); err != nil {
		t.Fatal(err)
	}

	rec2 := httptest.NewRecorder()
	h.importCreateJob(rec2, newImportUploadReq(t,
		[]importUpload{{rel: "b.md", data: []byte("# 标题二\n\n正文\n")}},
		map[string]string{"targetDir": "root/inbox"}))
	if rec2.Code != http.StatusCreated {
		t.Fatalf("status after cancel = %d, want 201; body=%s", rec2.Code, rec2.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("created body = %s err=%v", rec2.Body.String(), err)
	}
	if !validImportJobID(created.ID) {
		t.Fatalf("created id = %q, invalid", created.ID)
	}
}

// 并发上传：同一时刻只允许建出 1 个任务（另一个必须 409），不会堆队列。
func TestImportCreateJobConcurrentOnlyOneWins(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	m := newImportManager(st)
	h := &handler{s: st, imports: m}

	const n = 4
	codes := make([]int, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			req := newImportUploadReq(t, []importUpload{{rel: "c.md", data: []byte("# 并发\n\n正文\n")}}, map[string]string{"targetDir": "root/inbox"})
			<-start
			h.importCreateJob(rec, req)
			codes[i] = rec.Code
		}(i)
	}
	close(start)
	wg.Wait()

	created, busy, other := 0, 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			busy++
		default:
			other++
		}
	}
	if created != 1 || busy != n-1 || other != 0 {
		t.Fatalf("codes = %v, want 1×201 + %d×409", codes, n-1)
	}
	if active := m.listJobs(true); len(active) != 1 {
		t.Fatalf("active jobs = %d, want 1", len(active))
	}
	// 被 409 拒掉的那几次必须把半截任务目录清干净（锁内二次检查 → 409 → defer 清理）
	if dirs := importDirCount(t, st); dirs != 1 {
		t.Fatalf("job dirs = %d, want 1（被拒的上传不能留下任务目录）", dirs)
	}
}
