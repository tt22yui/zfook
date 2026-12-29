package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/tt22yui/zfook/store"
)

const Version = "0.2.8"

// New 组装全部 /api 路由、附件静态服务与前端 SPA 兜底。
func New(s *store.Store, dist fs.FS) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(securityHeaders)

	h := &handler{s: s, imports: newImportManager(s)}
	// 导入任务的后台 worker：懒启动一次，顺带恢复上次没跑完的任务
	h.imports.start()

	r.Route("/api", func(r chi.Router) {
		r.Get("/health", h.health)
		r.Get("/tree", h.tree)
		r.Get("/notes", h.listNotes)
		r.Post("/notes", h.createNote)
		r.Post("/notes/move", h.moveNote)
		r.Get("/notes/*", h.getNote)
		r.Put("/notes/*", h.updateNote)
		r.Delete("/notes/*", h.deleteNote)
		r.Post("/dirs", h.createDir)
		r.Post("/dirs/move", h.moveDir)
		r.Put("/dirs/*", h.renameDir)
		r.Patch("/dirs/*", h.setDirColor)
		r.Delete("/dirs/*", h.deleteDir)
		r.Get("/trash", h.listTrash)
		r.Post("/trash/restore", h.restoreTrash)
		r.Delete("/trash/*", h.destroyTrash)
		r.Get("/search", h.search)
		r.Get("/tags", h.tags)
		r.Get("/ui", h.getUI)
		r.Put("/ui", h.putUI)
		r.Post("/upload", h.upload)
		r.Post("/reindex", h.reindex)
		r.Post("/export/pdf", h.exportPDF)
		r.Post("/import/jobs", h.importCreateJob)
		r.Get("/import/jobs", h.importListJobs)
		r.Get("/import/jobs/{id}", h.importGetJob)
		r.Post("/import/jobs/{id}/cancel", h.importCancelJob)
		r.Post("/import/jobs/{id}/undo", h.importUndoJob)
		r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
			writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "不支持的请求方法")
		})
		r.NotFound(func(w http.ResponseWriter, r *http.Request) {
			writeErr(w, http.StatusNotFound, "not_found", "接口不存在")
		})
	})

	// 附件：只服务图片，禁止目录穿越
	r.Get("/attachments/*", func(w http.ResponseWriter, r *http.Request) {
		name, err := url.PathUnescape(chi.URLParam(r, "*"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		name = strings.TrimPrefix(name, "/")
		if name == "" || strings.Contains(name, "..") || !store.IsImageName(name) {
			http.NotFound(w, r)
			return
		}
		p := filepath.Join(s.AttachmentsRoot(), filepath.FromSlash(name))
		if _, err := os.Stat(p); err != nil {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, p)
	})

	// 前端静态资源 + SPA 兜底
	fileServer := http.FileServerFS(dist)
	spa := func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
			writeErr(w, http.StatusNotFound, "not_found", "接口不存在")
			return
		}
		clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if clean != "" && clean != "." {
			if f, err := dist.Open(clean); err == nil {
				if st, err := f.Stat(); err == nil && !st.IsDir() {
					if ct := mime.TypeByExtension(path.Ext(clean)); ct != "" {
						w.Header().Set("Content-Type", ct)
					}
					w.Header().Set("Cache-Control", cacheControlFor(clean))
					f.Close()
					fileServer.ServeHTTP(w, r)
					return
				}
				f.Close()
			}
		}
		// fallback 到 index.html
		idx, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// index.html 必须每次回源校验：升级后旧的 index 会指向已不存在的 hash 资源
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(idx)
	}
	r.NotFound(spa)
	r.Get("/*", spa)

	return r
}

// securityHeaders 是全局的基础安全响应头（没有 CSP：Vditor 大量依赖内联 style，
// 需要单独验证后再加，这里只放不会破坏页面的两项）。
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// cacheControlFor 返回静态资源的缓存策略：
// assets/ 下是 Vite 产出的带内容 hash 的文件，可以长期缓存；其余（favicon、vditor 资源等）
// 没有 hash，必须每次校验，避免升级后拿到旧文件。
func cacheControlFor(clean string) string {
	if strings.HasPrefix(clean, "assets/") {
		return "public, max-age=31536000, immutable"
	}
	return "no-cache"
}

type handler struct {
	s *store.Store

	// imports 管理后台导入任务（状态在 <data>/.imports/<id>/job.json）
	imports *importManager
}

/* ---------------- helpers ---------------- */

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{"code": code, "message": msg},
	})
}

func storeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrInvalidID):
		writeErr(w, http.StatusBadRequest, "invalid_id", "笔记 id 不合法")
	case errors.Is(err, store.ErrRootProtected):
		// 放在 ErrInvalidDir 之前：root 受保护要能和"路径写错"区分开
		writeErr(w, http.StatusBadRequest, "root_protected", "根目录不可重命名、移动或删除")
	case errors.Is(err, store.ErrInvalidDir):
		writeErr(w, http.StatusBadRequest, "invalid_dir", "目录不合法")
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not_found", "笔记不存在")
	case errors.Is(err, store.ErrEmptyNote):
		writeErr(w, http.StatusBadRequest, "empty_note", "空笔记不会保存")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "conflict", "目标已存在")
	case errors.Is(err, store.ErrDirNotEmpty):
		writeErr(w, http.StatusConflict, "dir_not_empty", "目录非空，请先移走或删除其中的内容")
	case errors.Is(err, store.ErrUnsupportedUpload):
		writeErr(w, http.StatusBadRequest, "unsupported_file", "只支持 png / jpg / gif / webp 图片")
	case errors.Is(err, store.ErrUploadTooLarge):
		writeErr(w, http.StatusRequestEntityTooLarge, "file_too_large", "图片不能超过 20MB")
	case errors.Is(err, store.ErrEmptyUpload):
		writeErr(w, http.StatusBadRequest, "empty_file", "文件为空")
	case errors.Is(err, store.ErrInvalidColor):
		writeErr(w, http.StatusBadRequest, "invalid_color", "颜色格式不正确")
	default:
		// 未分类错误只写服务端日志：err.Error() 可能带出服务器的绝对路径等信息
		log.Printf("zfook: 内部错误: %v", err)
		writeErr(w, http.StatusInternalServerError, "internal", "服务器内部错误")
	}
}

// errBodyTooLarge 请求体超过上限。调用方用 readJSONOrErr 把它映射成 413。
var errBodyTooLarge = errors.New("body too large")

func readJSON(r *http.Request, maxBytes int64, dst any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		return err
	}
	if int64(len(body)) > maxBytes {
		return errBodyTooLarge
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("invalid json: %w", err)
	}
	return nil
}

// readJSONOrErr 读 JSON 请求体并顺便把错误写成 HTTP 响应：
// 超限 → 413 too_large，其余（非法 JSON 等）→ 400 bad_request。
// 返回 false 表示已经写过错误响应，调用方直接 return 即可。
func readJSONOrErr(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	if err := readJSON(r, maxBytes, dst); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "请求内容过大")
			return false
		}
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return false
	}
	return true
}

func wildcardID(r *http.Request) string {
	v := chi.URLParam(r, "*")
	if dec, err := url.PathUnescape(v); err == nil {
		v = dec
	}
	return strings.TrimPrefix(v, "/")
}

/* ---------------- handlers ---------------- */

func (h *handler) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "service": "zfook", "version": Version})
}

// tree 返回整棵目录树：从 v2（隐藏根目录 root）起固定是 {"root": TreeNode} 单根形态，
// 前端把 root.dirs 当成可见顶层目录、root.notes 当成根级笔记。
func (h *handler) tree(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	root := h.s.BuildTree(q.Get("tag"), q.Get("q"))
	writeJSON(w, http.StatusOK, map[string]any{"root": root})
}

func (h *handler) listNotes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	dir := strings.Trim(strings.ReplaceAll(q.Get("dir"), "\\", "/"), "/")
	tag := strings.TrimPrefix(strings.TrimSpace(q.Get("tag")), "#")
	limit := 50
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 && v <= 500 {
		limit = v
	}
	offset := 0
	if v, err := strconv.Atoi(q.Get("cursor")); err == nil && v > 0 {
		offset = v
	}
	all := h.s.AllNoteMeta()
	filtered := make([]store.NoteMeta, 0, len(all))
	for _, m := range all {
		if dir != "" && m.Dir != dir && !strings.HasPrefix(m.Dir, dir+"/") {
			continue
		}
		if tag != "" {
			ok := false
			for _, t := range m.Tags {
				if t == tag {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		filtered = append(filtered, m)
	}
	end := offset + limit
	if end > len(filtered) {
		end = len(filtered)
	}
	if offset > len(filtered) {
		offset = len(filtered)
	}
	next := ""
	if end < len(filtered) {
		next = strconv.Itoa(end)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": filtered[offset:end], "nextCursor": next})
}

type createReq struct {
	Dir     string   `json:"dir"`
	Title   string   `json:"title"`
	Content string   `json:"content"`
	Tags    []string `json:"tags"`
}

func (h *handler) createNote(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if !readJSONOrErr(w, r, 8<<20, &req) {
		return
	}
	n, err := h.s.CreateNote(req.Dir, req.Content, req.Tags, req.Title)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, n)
}

func (h *handler) getNote(w http.ResponseWriter, r *http.Request) {
	n, err := h.s.ReadNote(wildcardID(r))
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

type updateReq struct {
	Title   *string   `json:"title"`
	Content string    `json:"content"`
	Tags    *[]string `json:"tags"`
}

func (h *handler) updateNote(w http.ResponseWriter, r *http.Request) {
	var req updateReq
	if !readJSONOrErr(w, r, 8<<20, &req) {
		return
	}
	var tags []string
	if req.Tags != nil {
		tags = *req.Tags
	} else {
		tags = nil // 保留原标签
	}
	n, err := h.s.UpdateNote(wildcardID(r), req.Content, tags, req.Title)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

func (h *handler) deleteNote(w http.ResponseWriter, r *http.Request) {
	n, err := h.s.DeleteNote(wildcardID(r))
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "note": n.Meta()})
}

func (h *handler) moveNote(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID    string `json:"id"`
		Dir   string `json:"dir"`
		Index int    `json:"index"`
	}
	if !readJSONOrErr(w, r, 1<<20, &req) {
		return
	}
	n, err := h.s.MoveNote(req.ID, req.Dir, req.Index)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

func (h *handler) moveDir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path   string `json:"path"`
		Parent string `json:"parent"`
		Index  int    `json:"index"`
	}
	if !readJSONOrErr(w, r, 1<<20, &req) {
		return
	}
	newPath, err := h.s.MoveDir(req.Path, req.Parent, req.Index)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": newPath})
}

func (h *handler) createDir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !readJSONOrErr(w, r, 1<<20, &req) {
		return
	}
	clean, err := h.s.CreateDir(req.Path)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"path": clean})
}

func (h *handler) deleteDir(w http.ResponseWriter, r *http.Request) {
	trashed, err := h.s.DeleteDir(wildcardID(r))
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "trashed": trashed})
}

func (h *handler) renameDir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		To string `json:"to"`
	}
	if !readJSONOrErr(w, r, 1<<20, &req) {
		return
	}
	to, err := h.s.RenameDir(wildcardID(r), req.To)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": to})
}

// setDirColor 设置目录颜色（PATCH /api/dirs/*）：body {color, recursive?}。
// color 为空字符串表示清除；recursive=true 时应用到整棵子树。
func (h *handler) setDirColor(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Color     string `json:"color"`
		Recursive bool   `json:"recursive"`
	}
	if !readJSONOrErr(w, r, 1<<20, &req) {
		return
	}
	color, err := h.s.SetDirColor(wildcardID(r), req.Color, req.Recursive)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "color": color})
}

type trashItem struct {
	store.NoteMeta
	DaysLeft int `json:"daysLeft"`
}

func (h *handler) listTrash(w http.ResponseWriter, r *http.Request) {
	items, err := h.s.ListTrash()
	if err != nil {
		storeErr(w, err)
		return
	}
	out := make([]trashItem, 0, len(items))
	for _, m := range items {
		out = append(out, trashItem{NoteMeta: m, DaysLeft: store.DaysLeft(m.DeletedAt)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (h *handler) restoreTrash(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !readJSONOrErr(w, r, 1<<20, &req) {
		return
	}
	n, err := h.s.RestoreTrash(req.ID)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

func (h *handler) destroyTrash(w http.ResponseWriter, r *http.Request) {
	if err := h.s.DestroyTrash(wildcardID(r)); err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	limit := 20
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 50 {
		limit = v
	}
	items, total, err := h.s.SearchWithTotal(q, limit)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (h *handler) tags(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": h.s.Tags()})
}

func (h *handler) getUI(w http.ResponseWriter, r *http.Request) {
	b, err := h.s.ReadUI()
	if err != nil {
		storeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (h *handler) putUI(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	var probe map[string]any
	if err := json.Unmarshal(body, &probe); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid json")
		return
	}
	compact, _ := json.Marshal(probe)
	if err := h.s.WriteUI(compact); err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *handler) upload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 25<<20)
	if err := r.ParseMultipartForm(25 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "需要 multipart 上传")
		return
	}
	var name string
	var data []byte
	if f, hdr, err := r.FormFile("file"); err == nil {
		defer f.Close()
		name = hdr.Filename
		var rerr error
		data, rerr = io.ReadAll(f)
		if rerr != nil {
			// 读一半失败（连接断了 / 超过 MaxBytesReader 上限）：不能把半截数据当图片存下去
			writeErr(w, http.StatusBadRequest, "bad_request", "读取上传文件失败")
			return
		}
	} else if r.MultipartForm != nil {
		// 退而求其次：取第一个上传文件
	outer:
		for _, fhs := range r.MultipartForm.File {
			for _, fh := range fhs {
				name = fh.Filename
				file, err := fh.Open()
				if err != nil {
					continue
				}
				data, err = io.ReadAll(file)
				file.Close()
				if err != nil {
					writeErr(w, http.StatusBadRequest, "bad_request", "读取上传文件失败")
					return
				}
				break outer
			}
		}
	}
	url, err := h.s.SaveUpload(name, data)
	if err != nil {
		storeErr(w, err)
		return
	}
	// 同时兼容 Vditor 默认上传响应格式与简单的 {url}
	writeJSON(w, http.StatusOK, map[string]any{
		"url":  url,
		"code": 0,
		"msg":  "",
		"data": map[string]any{
			"errFiles": []string{},
			"succMap":  map[string]string{name: url},
		},
	})
}

func (h *handler) reindex(w http.ResponseWriter, r *http.Request) {
	if err := h.s.Reindex(); err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
