package api

import (
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tt22yui/zfook/importer"
	"github.com/tt22yui/zfook/store"
)

// 上传体积上限（测试里会临时调小，所以用变量而不是常量）。
var (
	maxImportBody       int64 = 300 << 20 // 单次上传总大小上限
	maxImportSingleFile int64 = 200 << 20 // 单个文件上限（.onepkg 可能较大）
)

const (
	maxImportFiles      = 3000
	maxImportFieldBytes = 8 << 10 // 表单字段（相对路径 / 选项）长度上限
)

// errPartTooLarge 单个上传 part 超过大小上限。
var errPartTooLarge = errors.New("part too large")

// truthy 兼容 "1" / "true" / "on" 之类的布尔字段写法。
func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

func isMaxBytesErr(err error) bool {
	var mbe *http.MaxBytesError
	return errors.As(err, &mbe)
}

// readSmallPart 读一个小的表单字段。
func readSmallPart(r io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxImportFieldBytes))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// writePartToFile 把上传 part 流式写到磁盘（不整块读进内存），超过 limit 直接报错。
func writePartToFile(r io.Reader, dst string, limit int64) (int64, error) {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(f, io.LimitReader(r, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return n, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return n, closeErr
	}
	if n > limit {
		_ = os.Remove(dst)
		return n, errPartTooLarge
	}
	return n, nil
}

// importBusyMsg 已有后台导入任务时的统一提示（前端直接展示）。
const importBusyMsg = "已有后台导入任务在进行中，同一时间只支持一个"

// importCreateJob：上传文件，落盘后返回任务号，由后台 worker 自动解析并写入笔记。
//
//	POST /api/import/jobs  multipart：paths=<相对路径> + files=<文件> 交替，末尾是选项字段
//
// 用 MultipartReader 流式读：原件直接写到 .imports/<id>/inputs/，不进内存。
// 服务端互斥：已有排队 / 解析 / 写入中的任务时直接 409（import_busy），不再堆队列。
func (h *handler) importCreateJob(w http.ResponseWriter, r *http.Request) {
	// 先做一次便宜的前置检查：已有活跃任务就别让客户端白传几百 MB
	if h.imports.activeJobID() != "" {
		writeErr(w, http.StatusConflict, "import_busy", importBusyMsg)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBody)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "需要 multipart 上传")
		return
	}

	id := newImportJobID()
	dir := h.imports.jobDir(id)
	inputsDir := h.imports.inputsDir(id)
	if err := os.MkdirAll(inputsDir, 0o755); err != nil {
		log.Printf("zfook: 创建导入任务目录失败: %v", err)
		writeErr(w, http.StatusInternalServerError, "internal", "创建导入任务失败")
		return
	}
	// 任何失败路径都要把半截任务目录删掉，不留垃圾
	keepDir := false
	defer func() {
		if !keepDir {
			_ = os.RemoveAll(dir)
		}
	}()

	opts := importOptions{TargetDir: "inbox", Conflict: "rename", KeepDirs: true, KeepMtime: true}
	var pathQueue []string
	noteFiles := 0
	ignored := 0

	failUpload := func(err error) bool {
		switch {
		case isMaxBytesErr(err):
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "文件总大小超过 300MB 上限，请分批导入")
		case errors.Is(err, io.ErrUnexpectedEOF):
			writeErr(w, http.StatusBadRequest, "bad_request", "上传数据不完整，请重试")
		default:
			writeErr(w, http.StatusBadRequest, "bad_request", "读取上传数据失败")
		}
		return false
	}

	for {
		part, perr := mr.NextPart()
		if perr != nil {
			if errors.Is(perr, io.EOF) {
				break
			}
			failUpload(perr)
			return
		}
		field := part.FormName()
		switch field {
		case "paths":
			v, rerr := readSmallPart(part)
			_ = part.Close()
			if rerr != nil {
				failUpload(rerr)
				return
			}
			pathQueue = append(pathQueue, v)

		case "files":
			rel := ""
			if len(pathQueue) > 0 {
				rel = pathQueue[0]
				pathQueue = pathQueue[1:]
			}
			if rel == "" {
				rel = part.FileName()
			}
			clean, okPath := importer.CleanRelPath(rel)
			_, isNote := importer.SupportedNoteExt(clean)
			if !okPath || (!isNote && !importer.IsAssetExt(clean)) {
				// 隐藏/非法路径与不支持的扩展名：丢弃内容，只计数
				ignored++
				_, derr := io.Copy(io.Discard, part)
				_ = part.Close()
				if derr != nil {
					failUpload(derr)
					return
				}
				continue
			}
			if isNote {
				noteFiles++
				if noteFiles > maxImportFiles {
					_ = part.Close()
					writeErr(w, http.StatusBadRequest, "bad_request", "单次最多导入 3000 个文件，请分批导入")
					return
				}
			}
			dst := filepath.Join(inputsDir, filepath.FromSlash(clean))
			if merr := os.MkdirAll(filepath.Dir(dst), 0o755); merr != nil {
				_ = part.Close()
				log.Printf("zfook: 创建上传目录失败: %v", merr)
				writeErr(w, http.StatusInternalServerError, "internal", "保存上传文件失败")
				return
			}
			_, werr := writePartToFile(part, dst, maxImportSingleFile)
			_ = part.Close()
			if werr != nil {
				if errors.Is(werr, errPartTooLarge) {
					writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "单个文件超过 200MB 上限："+clean)
					return
				}
				failUpload(werr)
				return
			}

		case "targetDir", "conflict", "keepDirs", "keepMtime":
			v, rerr := readSmallPart(part)
			_ = part.Close()
			if rerr != nil {
				failUpload(rerr)
				return
			}
			switch field {
			case "targetDir":
				opts.TargetDir = v
			case "conflict":
				opts.Conflict = v
			case "keepDirs":
				opts.KeepDirs = truthy(v)
			case "keepMtime":
				opts.KeepMtime = truthy(v)
			}

		default:
			_, derr := io.Copy(io.Discard, part)
			_ = part.Close()
			if derr != nil {
				failUpload(derr)
				return
			}
		}
	}

	if noteFiles == 0 {
		writeErr(w, http.StatusBadRequest, "bad_request", "没有可导入的笔记文件（支持 .one / .onepkg / .md / .markdown / .txt）")
		return
	}

	// 选项归一：targetDir 为空表示根目录（与 inbox / notes 平级的顶层）；
	// 非空时必须是合法目录，非法回退 inbox；重名策略只有 rename / skip。
	opts.TargetDir = strings.Trim(strings.ReplaceAll(strings.TrimSpace(opts.TargetDir), "\\", "/"), "/")
	if opts.TargetDir != "" {
		if t, terr := store.CleanDir(opts.TargetDir); terr == nil && t != "" {
			opts.TargetDir = t
		} else {
			opts.TargetDir = "inbox"
		}
	}
	if opts.Conflict != "skip" {
		opts.Conflict = "rename"
	}
	if ignored > 0 {
		log.Printf("zfook: 导入任务 %s 忽略了 %d 个不支持的文件", id, ignored)
	}

	now := time.Now()
	job := &importJob{
		ID:        id,
		CreatedAt: now,
		UpdatedAt: now,
		Status:    importStatusQueued,
		Phase:     importStatusQueued,
		Progress:  importProgress{Message: "已上传，等待后台处理"},
		Options:   opts,
		Results:   []importer.CommitResult{},
	}
	// 权威互斥检查：上传期间可能有另一个上传先建好了任务，这里在锁里再确认一次。
	// 命中则 409（defer 会把这次半截任务目录删掉，不留垃圾）。
	h.imports.createMu.Lock()
	if h.imports.activeJobID() != "" {
		h.imports.createMu.Unlock()
		writeErr(w, http.StatusConflict, "import_busy", importBusyMsg)
		return
	}
	if err := saveImportJob(dir, job); err != nil {
		h.imports.createMu.Unlock()
		log.Printf("zfook: 写入导入任务失败: %v", err)
		writeErr(w, http.StatusInternalServerError, "internal", "创建导入任务失败")
		return
	}
	keepDir = true
	h.imports.enqueue(id)
	h.imports.createMu.Unlock()
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// importListJobs：列出导入任务摘要。active=1 只要排队/处理中的，否则最近 20 个。
func (h *handler) importListJobs(w http.ResponseWriter, r *http.Request) {
	active := truthy(r.URL.Query().Get("active"))
	writeJSON(w, http.StatusOK, map[string]any{"jobs": h.imports.listJobs(active)})
}

// importJobIDFromPath 取路径里的任务编号并校验格式。
func importJobIDFromPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "id")))
	if !validImportJobID(id) {
		writeErr(w, http.StatusBadRequest, "invalid_id", "导入任务编号不合法")
		return "", false
	}
	return id, true
}

// importGetJob：读取任务完整状态（前端轮询进度用）。
// 只有「任务目录/文件确实不存在」才是 404；读失败（Windows 上被并发写占用等）返回 503，
// 让前端继续轮询，而不是把正在跑的任务当过期丢掉。
func (h *handler) importGetJob(w http.ResponseWriter, r *http.Request) {
	id, ok := importJobIDFromPath(w, r)
	if !ok {
		return
	}
	job, _, err := h.imports.getJob(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(w, http.StatusNotFound, "not_found", "导入任务不存在或已过期")
			return
		}
		log.Printf("zfook: 读取导入任务 %s 失败: %v", id, err)
		writeErr(w, http.StatusServiceUnavailable, "busy", "读取任务状态失败，请稍后重试")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

// importCancelJob：取消任务（排队/解析/写入中都生效）。已终态时原样返回当前状态。
func (h *handler) importCancelJob(w http.ResponseWriter, r *http.Request) {
	id, ok := importJobIDFromPath(w, r)
	if !ok {
		return
	}
	job, err := h.imports.cancelJob(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(w, http.StatusNotFound, "not_found", "导入任务不存在或已过期")
			return
		}
		log.Printf("zfook: 取消导入任务 %s 失败: %v", id, err)
		writeErr(w, http.StatusServiceUnavailable, "busy", "读取任务状态失败，请稍后重试")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

// importUndoJob：撤销本次导入（把新建的笔记整体移入回收站）。幂等。
func (h *handler) importUndoJob(w http.ResponseWriter, r *http.Request) {
	id, ok := importJobIDFromPath(w, r)
	if !ok {
		return
	}
	trashed, ids, err := h.imports.undoJob(id)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			writeErr(w, http.StatusNotFound, "not_found", "导入任务不存在或已过期")
		case errors.Is(err, errImportNotFinished):
			writeErr(w, http.StatusConflict, "not_finished", "导入任务尚未结束，暂时不能撤销")
		default:
			log.Printf("zfook: 撤销导入任务 %s 失败: %v", id, err)
			writeErr(w, http.StatusServiceUnavailable, "busy", "读取任务状态失败，请稍后重试")
		}
		return
	}
	if ids == nil {
		ids = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "trashed": trashed, "ids": ids})
}
