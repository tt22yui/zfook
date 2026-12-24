package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/tt22yui/zfook/importer"
)

const (
	maxImportBody       = 300 << 20 // 单次上传总大小上限
	maxImportSingleFile = 200 << 20 // 单个文件上限（.onepkg 可能较大）
	maxImportFiles      = 3000
	importSessionTTL    = 30 * time.Minute
)

type importSession struct {
	createdAt time.Time
	res       *importer.Result
}

func newImportID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Now().Format("20060102150405.000000000")
	}
	return hex.EncodeToString(b[:])
}

// purgeImportSessionsLocked 清理过期会话（调用方需持有 importMu）。
func (h *handler) purgeImportSessionsLocked() {
	if h.imports == nil {
		h.imports = map[string]*importSession{}
		return
	}
	now := time.Now()
	for id, s := range h.imports {
		if now.Sub(s.createdAt) > importSessionTTL {
			s.res.Cleanup()
			delete(h.imports, id)
		}
	}
}

// importAnalyze：接收上传文件，解析成待导入清单（不落盘笔记与附件）。
//
//	POST /api/import/analyze  multipart: files=<file>... & paths=<相对路径>...（一一对应）
func (h *handler) importAnalyze(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBody)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "文件总大小超过 300MB 上限，请分批导入")
			return
		}
		writeErr(w, http.StatusBadRequest, "bad_request", "需要 multipart 上传")
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	fhs := r.MultipartForm.File["files"]
	paths := r.MultipartForm.Value["paths"]
	if len(fhs) == 0 {
		writeErr(w, http.StatusBadRequest, "bad_request", "没有选择要导入的文件")
		return
	}
	if len(fhs) > maxImportFiles {
		writeErr(w, http.StatusBadRequest, "bad_request", "单次最多导入 3000 个文件，请分批导入")
		return
	}
	inputs := make([]importer.InputFile, 0, len(fhs))
	for i, fh := range fhs {
		rel := ""
		if i < len(paths) {
			rel = strings.TrimSpace(paths[i])
		}
		if rel == "" {
			rel = fh.Filename
		}
		f, err := fh.Open()
		if err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "读取上传文件失败："+rel)
			return
		}
		data, err := io.ReadAll(io.LimitReader(f, maxImportSingleFile+1))
		f.Close()
		if err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "读取上传文件失败："+rel)
			return
		}
		if len(data) > maxImportSingleFile {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "单个文件超过 200MB 上限："+rel)
			return
		}
		inputs = append(inputs, importer.InputFile{Path: rel, Data: data})
	}

	bridge := importer.FindBridge()
	if bridge == "" {
		log.Printf("import analyze: OneNote 解析组件不可用：未找到 one2html（可用环境变量 ZFOOK_ONE2HTML 指定）")
	}
	res := importer.Analyze(inputs, bridge)
	for _, it := range res.Items {
		if it.Status == "error" {
			log.Printf("import analyze: %s [%s] 解析失败：%s", it.Source, it.Format, it.Error)
		}
	}

	id := newImportID()
	h.importMu.Lock()
	h.purgeImportSessionsLocked()
	h.imports[id] = &importSession{createdAt: time.Now(), res: res}
	h.importMu.Unlock()

	// 标题兜底（错误条目也要能显示）
	for i := range res.Items {
		if res.Items[i].Status == "ok" {
			res.Items[i].Title = importer.EffectiveTitle(&res.Items[i])
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      id,
		"items":   res.Items,
		"ignored": res.Ignored,
	})
}

type importCommitReq struct {
	ID        string `json:"id"`
	TargetDir string `json:"targetDir"`
	Conflict  string `json:"conflict"`
	KeepDirs  bool   `json:"keepDirs"`
	KeepMtime bool   `json:"keepMtime"`
}

// importCommit：用户确认后把待导入条目写成普通笔记。
//
//	POST /api/import/commit  JSON {id,targetDir,conflict,keepDirs,keepMtime}
func (h *handler) importCommit(w http.ResponseWriter, r *http.Request) {
	var req importCommitReq
	if !readJSONOrErr(w, r, 1<<20, &req) {
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "缺少导入会话编号")
		return
	}
	h.importMu.Lock()
	var sess *importSession
	if h.imports != nil {
		sess = h.imports[req.ID]
		delete(h.imports, req.ID)
	}
	h.importMu.Unlock()
	if sess == nil {
		writeErr(w, http.StatusGone, "import_expired", "导入会话已过期，请重新选择文件")
		return
	}
	defer sess.res.Cleanup()

	results, summary, err := importer.Commit(h.s, sess.res, importer.CommitOptions{
		TargetDir: req.TargetDir,
		Conflict:  req.Conflict,
		KeepDirs:  req.KeepDirs,
		KeepMtime: req.KeepMtime,
	})
	if err != nil {
		storeErr(w, err)
		return
	}
	if summary.Failed > 0 {
		log.Printf("import commit: 导入 %d 篇，跳过 %d 篇，失败 %d 篇", summary.Imported, summary.Skipped, summary.Failed)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"results": results,
		"summary": summary,
	})
}
