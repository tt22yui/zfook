package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/tt22yui/zfook/importer"
	"github.com/tt22yui/zfook/store"
)

// 导入任务的状态机：queued → parsing → committing → done，另有 failed / cancelled。
const (
	importStatusQueued     = "queued"
	importStatusParsing    = "parsing"
	importStatusCommitting = "committing"
	importStatusDone       = "done"
	importStatusFailed     = "failed"
	importStatusCancelled  = "cancelled"
)

const (
	// importJobKeep 是终态任务（job.json）的保留期：过期后连目录一起清理。
	importJobKeep = 24 * time.Hour
	// importSweepEvery 是兜底扫描间隔：支持重启续跑与过期清理。
	importSweepEvery = 2 * time.Second
	// importOrphanGrace 是没有/损坏 job.json 的任务目录的宽限期（上传中途被打断等）。
	importOrphanGrace = time.Hour
	// importQueueSize 是待处理任务队列长度（单 worker 串行消费）。
	importQueueSize = 64
	// importProgressEvery 是解析阶段进度写盘的最小间隔，避免逐文件 fsync。
	importProgressEvery = 150 * time.Millisecond
	// importFileRetries / importFileRetryDelay：Windows 上 job.json 正在被 rename 替换时，
	// 读者可能撞到共享冲突（"being used by another process"）。这里做几次短重试再判定失败，
	// 避免一次抖动就让 GET 返回 404、列表漏掉正在跑的任务。
	importFileRetries    = 4
	importFileRetryDelay = 20 * time.Millisecond
)

// 重启后无法续跑时的统一提示。
const importInterruptedMsg = "服务重启导致任务中断，请重新导入"

var reImportJobID = regexp.MustCompile(`^[a-f0-9]{16,32}$`)

// validImportJobID 校验任务编号：只允许 16~32 位小写十六进制，杜绝目录穿越。
func validImportJobID(id string) bool {
	return reImportJobID.MatchString(id)
}

// newImportJobID 生成任务编号（默认 20 位 hex）。
func newImportJobID() string {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%016x%04x", uint64(time.Now().UnixNano()), uint32(os.Getpid()))
	}
	return hex.EncodeToString(b[:])
}

type importProgress struct {
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Current string `json:"current"`
	Message string `json:"message,omitempty"`
}

type importOptions struct {
	TargetDir string `json:"targetDir"`
	Conflict  string `json:"conflict"` // rename | skip
	KeepDirs  bool   `json:"keepDirs"`
	KeepMtime bool   `json:"keepMtime"`
}

type importSummary struct {
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
}

// importJob 是 .imports/<id>/job.json 的结构，也是 GET /api/import/jobs/{id} 的响应。
type importJob struct {
	ID        string                  `json:"id"`
	CreatedAt time.Time               `json:"createdAt"`
	UpdatedAt time.Time               `json:"updatedAt"`
	Status    string                  `json:"status"`
	Phase     string                  `json:"phase"`
	Progress  importProgress          `json:"progress"`
	Options   importOptions           `json:"options"`
	Summary   importSummary           `json:"summary"`
	Results   []importer.CommitResult `json:"results"`
	Error     string                  `json:"error,omitempty"`
	Undone    bool                    `json:"undone"`
}

// importJobSummary 是列表接口的摘要（不带 results，避免上千行结果拖慢列表）。
type importJobSummary struct {
	ID        string         `json:"id"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
	Status    string         `json:"status"`
	Phase     string         `json:"phase"`
	Progress  importProgress `json:"progress"`
	Options   importOptions  `json:"options"`
	Summary   importSummary  `json:"summary"`
	Error     string         `json:"error,omitempty"`
	Undone    bool           `json:"undone"`
}

func (j *importJob) summary() importJobSummary {
	return importJobSummary{
		ID:        j.ID,
		CreatedAt: j.CreatedAt,
		UpdatedAt: j.UpdatedAt,
		Status:    j.Status,
		Phase:     j.Phase,
		Progress:  j.Progress,
		Options:   j.Options,
		Summary:   j.Summary,
		Error:     j.Error,
		Undone:    j.Undone,
	}
}

// isActiveStatus 判断任务是否还在处理中。
func isActiveStatus(status string) bool {
	switch status {
	case importStatusQueued, importStatusParsing, importStatusCommitting:
		return true
	}
	return false
}

// isTerminalStatus 判断任务是否已终结。
func isTerminalStatus(status string) bool {
	return status == importStatusDone || status == importStatusFailed || status == importStatusCancelled
}

// importManager 是进程内的导入任务调度器：单 worker 串行处理任务（保护 one2html 资源），
// 状态以 .imports/<id>/job.json 为准，启动/定期扫描保证重启后能续跑与清理。
type importManager struct {
	s *store.Store

	mu      sync.Mutex
	cancels map[string]context.CancelFunc
	pending map[string]bool      // 已请求取消但还没开始跑的任务
	queued  map[string]bool      // 已入队的任务，避免重复入队
	settled map[string]time.Time // 已处理过的终态任务 → 保留期截止时间

	queue chan string

	// createMu 串行化「检查有没有活跃任务 + 落盘建任务」，保证同一时间只有一个后台导入任务
	//（服务端互斥，兜住两个并发上传同时通过检查的情况）。
	createMu sync.Mutex

	startOnce sync.Once
}

func newImportManager(s *store.Store) *importManager {
	return &importManager{
		s:       s,
		cancels: map[string]context.CancelFunc{},
		pending: map[string]bool{},
		queued:  map[string]bool{},
		settled: map[string]time.Time{},
		queue:   make(chan string, importQueueSize),
	}
}

// start 起后台 worker（只起一次）。
func (m *importManager) start() {
	m.startOnce.Do(func() {
		go m.loop()
	})
}

func (m *importManager) loop() {
	m.sweep()
	t := time.NewTicker(importSweepEvery)
	defer t.Stop()
	for {
		select {
		case id := <-m.queue:
			m.mu.Lock()
			delete(m.queued, id)
			m.mu.Unlock()
			m.runJob(id)
		case <-t.C:
			m.sweep()
		}
	}
}

// enqueue 把任务放进待处理队列（队列满时留给下一轮 sweep 兜底）。
func (m *importManager) enqueue(id string) {
	m.mu.Lock()
	if m.queued[id] {
		m.mu.Unlock()
		return
	}
	m.queued[id] = true
	m.mu.Unlock()
	select {
	case m.queue <- id:
	default:
		m.mu.Lock()
		delete(m.queued, id)
		m.mu.Unlock()
	}
}

/* ---------------- 目录 / 文件 ---------------- */

func (m *importManager) jobDir(id string) string {
	return filepath.Join(m.s.ImportsRoot(), id)
}

func (m *importManager) inputsDir(id string) string {
	return filepath.Join(m.jobDir(id), "inputs")
}

func (m *importManager) parsedDir(id string) string {
	return filepath.Join(m.jobDir(id), "parsed")
}

// cleanupImportResidue 删掉任务目录下的中间产物，只保留很小的 job.json（供查看结果 / 撤销）。
func cleanupImportResidue(dir string) {
	for _, sub := range []string{"inputs", "parsed"} {
		p := filepath.Join(dir, sub)
		if _, err := os.Stat(p); err == nil {
			_ = os.RemoveAll(p)
		}
	}
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// readImportJob 读取任务目录里的 job.json。
// 读失败（非「文件不存在」）时短重试：worker 正在原子替换 job.json 时，
// Windows 上的读者可能撞到共享冲突，直接把这种瞬时错误当 404 会让前端误判任务过期。
func readImportJob(dir string) (*importJob, error) {
	p := filepath.Join(dir, "job.json")
	var lastErr error
	for i := 0; i < importFileRetries; i++ {
		raw, err := os.ReadFile(p)
		switch {
		case err == nil:
			var job importJob
			if uerr := json.Unmarshal(raw, &job); uerr != nil {
				lastErr = fmt.Errorf("%w: %v", errBadJobFile, uerr)
			} else if !validImportJobID(job.ID) {
				lastErr = errBadJobFile
			} else {
				if job.Results == nil {
					job.Results = []importer.CommitResult{}
				}
				return &job, nil
			}
		case errors.Is(err, fs.ErrNotExist):
			// 明确不存在：保持 404 语义，不重试
			return nil, err
		default:
			lastErr = err
		}
		if i+1 < importFileRetries {
			time.Sleep(importFileRetryDelay)
		}
	}
	return nil, lastErr
}

var errBadJobFile = errors.New("invalid job file")

// saveImportJob 原子写 job.json 并刷新 updatedAt。写失败同样短重试（读者短暂占用文件时）。
func saveImportJob(dir string, job *importJob) error {
	job.UpdatedAt = time.Now()
	if job.Results == nil {
		job.Results = []importer.CommitResult{}
	}
	b, err := json.Marshal(job)
	if err != nil {
		return err
	}
	p := filepath.Join(dir, "job.json")
	for i := 0; i < importFileRetries; i++ {
		if err = store.WriteFileAtomic(p, b); err == nil {
			return nil
		}
		if i+1 < importFileRetries {
			time.Sleep(importFileRetryDelay)
		}
	}
	return err
}

// readImportItems 读取解析阶段的 items.json。
func readImportItems(parsedDir string) ([]importer.ParsedItem, error) {
	return importer.ReadItems(parsedDir)
}

/* ---------------- 列表 / 读取 ---------------- */

// listJobs 列出任务摘要：active=true 只返回排队/处理中的，否则返回最近 20 个（按创建时间倒序）。
func (m *importManager) listJobs(active bool) []importJobSummary {
	out := []importJobSummary{}
	entries, err := os.ReadDir(m.s.ImportsRoot())
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !e.IsDir() || !validImportJobID(e.Name()) {
			continue
		}
		job, err := readImportJob(filepath.Join(m.s.ImportsRoot(), e.Name()))
		if err != nil {
			continue
		}
		if active && !isActiveStatus(job.Status) {
			continue
		}
		out = append(out, job.summary())
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if !active && len(out) > 20 {
		out = out[:20]
	}
	return out
}

// activeJobID 返回当前排队 / 处理中的任务号（没有返回空串）。
// 服务端互斥用：同一时间只支持一个后台导入任务，避免队列堆积与解析组件（one2html）资源冲突。
func (m *importManager) activeJobID() string {
	jobs := m.listJobs(true)
	if len(jobs) == 0 {
		return ""
	}
	return jobs[0].ID
}

// getJob 读取一个任务。任务文件不存在或内容已损坏都按「不存在」处理（前端会清记录回到第 1 步）；
// 只有真正的 I/O 失败（并发占用等）才原样上抛，交给接口回 503 让前端继续轮询。
func (m *importManager) getJob(id string) (*importJob, string, error) {
	dir := m.jobDir(id)
	job, err := readImportJob(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errBadJobFile) {
			return nil, dir, fs.ErrNotExist
		}
		return nil, dir, err
	}
	return job, dir, nil
}

/* ---------------- 取消 / 撤销 ---------------- */

// cancelJob 请求取消任务：处理中的立即中断（one2html 子进程会被杀掉），
// 还没开始跑的标记后交给 worker 收尾。已是终态时原样返回当前任务。
func (m *importManager) cancelJob(id string) (*importJob, error) {
	job, _, err := m.getJob(id)
	if err != nil {
		return nil, err
	}
	if isTerminalStatus(job.Status) {
		return job, nil
	}
	m.mu.Lock()
	if fn := m.cancels[id]; fn != nil {
		m.mu.Unlock()
		fn()
		return job, nil
	}
	m.pending[id] = true
	m.mu.Unlock()
	// 触发 worker：它会在安全点把任务收尾为 cancelled 并清理中间文件
	m.enqueue(id)
	return job, nil
}

// undoJob 把该任务新建的笔记全部移入回收站。幂等：已撤销再调用返回 trashed=0。
func (m *importManager) undoJob(id string) (int, []string, error) {
	job, dir, err := m.getJob(id)
	if err != nil {
		return 0, nil, err
	}
	if !isTerminalStatus(job.Status) {
		return 0, nil, errImportNotFinished
	}
	if job.Undone {
		return 0, []string{}, nil
	}
	ids := make([]string, 0, len(job.Results))
	trashed := 0
	for _, r := range job.Results {
		if r.Status != "created" || r.ID == "" {
			continue
		}
		ids = append(ids, r.ID)
		if _, derr := m.s.DeleteNote(r.ID); derr != nil {
			log.Printf("zfook: 导入撤销：删除笔记 %s 失败: %v", r.ID, derr)
			continue
		}
		trashed++
	}
	job.Undone = true
	if err := saveImportJob(dir, job); err != nil {
		log.Printf("zfook: 导入撤销：写入 job.json 失败: %v", err)
	}
	m.noteSettled(id, job.UpdatedAt)
	return trashed, ids, nil
}

var errImportNotFinished = errors.New("import job not finished")

// noteSettled 记录 / 刷新终态任务的保留期（撤销会顺延 updatedAt）。
func (m *importManager) noteSettled(id string, updatedAt time.Time) {
	if updatedAt.IsZero() {
		updatedAt = time.Now()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settled[id] = updatedAt.Add(importJobKeep)
}

/* ---------------- 兜底扫描 ---------------- */

// sweep 扫描 .imports：把需要续跑的任务入队，清理终态任务的残留与过期任务目录。
// 只由 worker goroutine 调用（除了 settled 表用锁保护）。
func (m *importManager) sweep() {
	root := m.s.ImportsRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("zfook: 读取导入任务目录失败: %v", err)
		}
		return
	}
	now := time.Now()
	for _, e := range entries {
		if !e.IsDir() || !validImportJobID(e.Name()) {
			continue
		}
		id := e.Name()
		dir := filepath.Join(root, id)

		m.mu.Lock()
		expire, settled := m.settled[id]
		m.mu.Unlock()
		if settled {
			if now.Before(expire) {
				continue
			}
			_ = os.RemoveAll(dir)
			m.mu.Lock()
			delete(m.settled, id)
			m.mu.Unlock()
			continue
		}

		job, err := readImportJob(dir)
		if err != nil {
			// job.json 缺失/损坏：可能是上传中途被打断留下的目录。
			// 留 1h 宽限期再整体清掉，避免和正在上传（还没写 job.json）的任务目录抢。
			if info, serr := e.Info(); serr == nil && now.Sub(info.ModTime()) > importOrphanGrace {
				_ = os.RemoveAll(dir)
			}
			continue
		}
		if isActiveStatus(job.Status) {
			m.enqueue(id)
			continue
		}
		// 终态：清掉残留中间目录，记下保留期
		cleanupImportResidue(dir)
		expire = job.UpdatedAt.Add(importJobKeep)
		if now.After(expire) {
			_ = os.RemoveAll(dir)
			continue
		}
		m.mu.Lock()
		m.settled[id] = expire
		m.mu.Unlock()
	}
}

/* ---------------- worker ---------------- */

// runJob 处理一个任务：按磁盘上的状态决定重新解析还是续跑落盘。
func (m *importManager) runJob(id string) {
	dir := m.jobDir(id)
	job, err := readImportJob(dir)
	if err != nil {
		return
	}
	if !isActiveStatus(job.Status) {
		return
	}
	m.mu.Lock()
	cancelRequested := m.pending[id]
	if cancelRequested {
		delete(m.pending, id)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if !cancelRequested {
		m.cancels[id] = cancel
	}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.cancels, id)
		m.mu.Unlock()
		cancel()
	}()
	if cancelRequested {
		m.finish(job, dir, importStatusCancelled, "")
		return
	}

	if job.Status == importStatusQueued || job.Status == importStatusParsing {
		m.parsePhase(ctx, job, dir)
		if job.Status != importStatusCommitting {
			return
		}
	}
	m.commitPhase(ctx, job, dir)
}

// parsePhase 解析阶段：inputs/ → parsed/。成功后把状态推进到 committing。
// 中间会把 job 的最终状态写好（failed / cancelled），调用方据 job.Status 判断是否继续。
func (m *importManager) parsePhase(ctx context.Context, job *importJob, dir string) {
	inputs := filepath.Join(dir, "inputs")
	parsed := filepath.Join(dir, "parsed")
	if !dirExists(inputs) {
		m.finish(job, dir, importStatusFailed, importInterruptedMsg)
		return
	}
	// 重新解析：清掉上次可能残留的解析产物
	_ = os.RemoveAll(parsed)
	job.Status = importStatusParsing
	job.Phase = importStatusParsing
	job.Error = ""
	job.Progress = importProgress{}
	if err := saveImportJob(dir, job); err != nil {
		m.finish(job, dir, importStatusFailed, "写入任务状态失败")
		return
	}

	bridge := importer.FindBridge()
	if bridge == "" {
		log.Printf("zfook: 导入任务 %s：OneNote 解析组件不可用（未找到 one2html，可用 ZFOOK_ONE2HTML 指定）", job.ID)
	}
	lastSave := time.Now()
	_, perr := importer.Parse(importer.ParseOptions{
		InputsDir: inputs,
		ParsedDir: parsed,
		Bridge:    bridge,
		Ctx:       ctx,
		OnProgress: func(p importer.Progress) {
			job.Progress = importProgress{Done: p.Done, Total: p.Total, Current: p.Current, Message: p.Message}
			if time.Since(lastSave) < importProgressEvery {
				return
			}
			lastSave = time.Now()
			_ = saveImportJob(dir, job)
		},
	})
	if perr != nil {
		if ctx.Err() != nil {
			m.finish(job, dir, importStatusCancelled, "")
			return
		}
		log.Printf("zfook: 导入任务 %s 解析失败: %v", job.ID, perr)
		m.finish(job, dir, importStatusFailed, "解析失败："+perr.Error())
		return
	}
	if ctx.Err() != nil {
		m.finish(job, dir, importStatusCancelled, "")
		return
	}
	items, ierr := readImportItems(parsed)
	if ierr != nil {
		log.Printf("zfook: 导入任务 %s 读取解析结果失败: %v", job.ID, ierr)
		m.finish(job, dir, importStatusFailed, "解析结果丢失，请重新导入")
		return
	}
	for _, it := range items {
		if it.Status == "error" {
			log.Printf("zfook: 导入任务 %s: %s [%s] 解析失败：%s", job.ID, it.Source, it.Format, it.Error)
		}
	}

	job.Status = importStatusCommitting
	job.Phase = importStatusCommitting
	total := 0
	for _, it := range items {
		if it.Status == "ok" {
			total++
		}
	}
	job.Progress = importProgress{Total: total}
	if err := saveImportJob(dir, job); err != nil {
		m.finish(job, dir, importStatusFailed, "写入任务状态失败")
	}
}

// commitPhase 落盘阶段：读 parsed/items.json 自动写入笔记。支持从已有 results 续跑。
func (m *importManager) commitPhase(ctx context.Context, job *importJob, dir string) {
	parsed := filepath.Join(dir, "parsed")
	if !dirExists(parsed) {
		m.finish(job, dir, importStatusFailed, importInterruptedMsg)
		return
	}
	items, ierr := readImportItems(parsed)
	if ierr != nil {
		if ctx.Err() != nil {
			m.finish(job, dir, importStatusCancelled, "")
			return
		}
		log.Printf("zfook: 导入任务 %s 读取解析结果失败: %v", job.ID, ierr)
		m.finish(job, dir, importStatusFailed, importInterruptedMsg)
		return
	}

	existing := map[int]bool{}
	for _, r := range job.Results {
		existing[r.Index] = true
	}
	prior := append([]importer.CommitResult(nil), job.Results...)
	cerr := importer.Commit(m.s, parsed, items, importer.CommitOptions{
		TargetDir: job.Options.TargetDir,
		Conflict:  job.Options.Conflict,
		KeepDirs:  job.Options.KeepDirs,
		KeepMtime: job.Options.KeepMtime,
	}, importer.CommitHooks{
		Ctx:          ctx,
		Existing:     existing,
		PriorResults: prior,
		OnResults: func(rows []importer.CommitResult) {
			// 每批结束无条件落盘：Commit 保证先回调 OnProgress 再回调 OnResults，
			// 所以这里一次写入就把「进度 + 结果 + 汇总」同步推进到同一批的末尾。
			// 崩溃窗口说明：笔记已经写进库里、job.json 还没更新是毫秒级窗口，重启续跑可能
			// 把这一批再导一遍（at-least-once），换来的是不需要记录每篇笔记的中间态。
			job.Results = append(job.Results, rows...)
			sum := importer.SummaryOf(job.Results)
			job.Summary = importSummary{Imported: sum.Imported, Skipped: sum.Skipped, Failed: sum.Failed}
			if err := saveImportJob(dir, job); err != nil {
				log.Printf("zfook: 导入任务 %s 写入进度失败: %v", job.ID, err)
			}
		},
		OnProgress: func(done, total int, current string) {
			// 只更新内存：落盘统一放在每批结束的 OnResults，避免「进度已推进但结果还没写」
			job.Progress = importProgress{Done: done, Total: total, Current: current}
		},
	})
	if cerr != nil {
		if ctx.Err() != nil {
			m.finish(job, dir, importStatusCancelled, "")
			return
		}
		log.Printf("zfook: 导入任务 %s 落盘失败: %v", job.ID, cerr)
		m.finish(job, dir, importStatusFailed, "写入笔记失败："+cerr.Error())
		return
	}
	if ctx.Err() != nil {
		m.finish(job, dir, importStatusCancelled, "")
		return
	}
	// 一篇都没写进去（全部解析失败 / 没有可用条目）：按失败结束，别静默 done 0/0/0
	sum := importer.SummaryOf(job.Results)
	if sum.Imported == 0 && sum.Skipped == 0 {
		msg := "没有解析出任何笔记"
		for _, r := range job.Results {
			if r.Status == "error" && r.Reason != "" {
				msg += "：" + r.Reason
				break
			}
		}
		m.finish(job, dir, importStatusFailed, msg)
		return
	}
	m.finish(job, dir, importStatusDone, "")
}

// finish 把任务置为终态、汇总结果、清理中间产物（inputs/、parsed/）并写 job.json。
func (m *importManager) finish(job *importJob, dir, status, errMsg string) {
	sum := importer.SummaryOf(job.Results)
	job.Summary = importSummary{Imported: sum.Imported, Skipped: sum.Skipped, Failed: sum.Failed}
	job.Status = status
	job.Phase = status
	job.Error = errMsg
	switch status {
	case importStatusDone:
		job.Progress = importProgress{Done: job.Progress.Total, Total: job.Progress.Total, Current: ""}
		job.Progress.Message = ""
	case importStatusCancelled:
		job.Progress.Message = "任务已取消，已导入的笔记保留"
	case importStatusFailed:
		job.Progress.Message = ""
		log.Printf("zfook: 导入任务 %s 失败：%s", job.ID, errMsg)
	}
	cleanupImportResidue(dir)
	if err := saveImportJob(dir, job); err != nil {
		log.Printf("zfook: 导入任务 %s 写入结果失败: %v", job.ID, err)
	}
	m.noteSettled(job.ID, job.UpdatedAt)
}
