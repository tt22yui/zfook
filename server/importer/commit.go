package importer

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tt22yui/zfook/store"
)

// DefaultCommitBatch 是落盘阶段每批写入的篇数：一批只保存一次 manifest、批量刷新索引。
const DefaultCommitBatch = 50

// CommitOptions 是落盘选项。
type CommitOptions struct {
	TargetDir string `json:"targetDir"`
	Conflict  string `json:"conflict"` // rename（默认，自动加序号）| skip
	KeepDirs  bool   `json:"keepDirs"`
	KeepMtime bool   `json:"keepMtime"`
}

// CommitResult 是单个条目的落盘结果。Status: created | skipped | error。
type CommitResult struct {
	Index  int    `json:"index"`
	ID     string `json:"id,omitempty"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Dir    string `json:"dir"`
	Images int    `json:"images"`
	Reason string `json:"reason,omitempty"`
}

// CommitSummary 是落盘汇总。
type CommitSummary struct {
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
}

// SummaryOf 按落盘结果统计汇总。
func SummaryOf(results []CommitResult) CommitSummary {
	var sum CommitSummary
	for _, r := range results {
		switch r.Status {
		case "created":
			sum.Imported++
		case "skipped":
			sum.Skipped++
		default:
			sum.Failed++
		}
	}
	return sum
}

// CommitHooks 让调用方（后台任务）在每批落盘后拿到结果、进度，并可中途取消 / 续跑。
type CommitHooks struct {
	BatchSize  int             // 每批篇数（<=0 用 DefaultCommitBatch）
	Ctx        context.Context // 取消信号：在批次间与被取消时尽快返回
	Existing   map[int]bool    // 已有结果的条目 index（服务重启后从结果续跑）
	// PriorResults 是续跑前已经写入的结果：收口目录内笔记顺序时要把它们排在本次新写入的前面。
	PriorResults []CommitResult
	OnResults    func([]CommitResult)
	OnProgress   func(done, total int, current string)
}

var (
	reNoteFile = regexp.MustCompile(`^notes/\d+\.md$`)
	reAssetKey = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// Commit 把 parsed 目录里的解析结果写成普通笔记：先按重名策略确定目录与标题，
// 再读正文、存附件、替换图片地址，最后按批调用 store.ImportNotes 落盘。
// contexts 取消时返回 ctx 的错误，已完成批次的笔记保持已落盘状态。
func Commit(st *store.Store, parsedDir string, items []ParsedItem, opt CommitOptions, hooks CommitHooks) (retErr error) {
	ctx := hooks.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	batchSize := hooks.BatchSize
	if batchSize <= 0 {
		batchSize = DefaultCommitBatch
	}
	conflict := opt.Conflict
	if conflict != "skip" {
		conflict = "rename"
	}
	// 目标位置：TargetDir 为空表示根目录（与 inbox / notes 平级的顶层）。
	// 保留目录结构时按条目相对路径建顶层 / 子目录；没有文件夹段的散文件（以及取消保留目录结构时）
	// 归入顶层「导入」目录，不直接挂在树根上（笔记必须属于某个目录）。
	target, err := store.CleanDir(opt.TargetDir)
	rootTarget := false
	if err != nil || target == "" {
		if strings.TrimSpace(opt.TargetDir) != "" {
			return store.ErrInvalidDir
		}
		rootTarget = true
		target = ""
	}
	if !rootTarget {
		if _, err := st.CreateDir(target); err != nil {
			return err
		}
	}
	fallbackDir := func() string {
		if rootTarget {
			return "导入"
		}
		return target
	}

	// 目标目录下已有的标题（含子目录），用于重名判断
	taken := map[string]map[string]bool{}
	for _, m := range st.AllNoteMeta() {
		d := m.Dir
		if d == "" {
			d = "inbox"
		}
		if taken[d] == nil {
			taken[d] = map[string]bool{}
		}
		taken[d][strings.TrimSpace(m.Title)] = true
	}

	assetsDir := filepath.Join(parsedDir, AssetsSubDir)
	assetCache := map[string]string{} // 资产 key → /attachments/...（同一任务内复用）

	// 记录每个目录里导入成功的笔记 id（按解析顺序）。ImportNotes 每批都插到目录顶部，
	// 同目录跨多批时批序会反过来；落盘结束（含中途取消）后按这里收口成解析顺序。
	ordered := map[string][]string{}
	addOrder := func(r CommitResult) {
		if r.Status != "created" || r.ID == "" {
			return
		}
		d := r.Dir
		if d == "" {
			d = "inbox"
		}
		if dc, derr := store.CleanDir(d); derr == nil {
			d = dc
		}
		ordered[d] = append(ordered[d], r.ID)
	}
	for _, r := range hooks.PriorResults {
		addOrder(r)
	}
	defer func() {
		if len(ordered) == 0 {
			return
		}
		if err := st.ReorderFolderNotes(ordered); err != nil && retErr == nil {
			retErr = err
		}
	}()

	remaining := make([]ParsedItem, 0, len(items))
	total := 0
	for _, it := range items {
		if hooks.Existing[it.Index] {
			continue
		}
		remaining = append(remaining, it)
		if it.Status == "ok" {
			total++
		}
	}
	done := 0
	if hooks.OnProgress != nil {
		hooks.OnProgress(0, total, "")
	}

	for start := 0; start < len(remaining); start += batchSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := start + batchSize
		if end > len(remaining) {
			end = len(remaining)
		}

		rows := make([]CommitResult, 0, end-start)
		pendingNotes := make([]store.ImportNote, 0, end-start)
		pendingRow := make([]int, 0, end-start) // pendingNotes[i] 在 rows 里的下标
		pendingImages := make([]int, 0, end-start)
		current := ""

		for _, it := range remaining[start:end] {
			if err := ctx.Err(); err != nil {
				return err
			}
			r := CommitResult{Index: it.Index, Title: it.Title}
			if it.Status != "ok" {
				r.Status = "error"
				r.Reason = it.Error
				if r.Reason == "" {
					r.Reason = "解析失败"
				}
				rows = append(rows, r)
				continue
			}
			done++
			current = it.Title

			dir := fallbackDir()
			if opt.KeepDirs && strings.TrimSpace(it.Dir) != "" {
				rel := strings.Trim(strings.ReplaceAll(it.Dir, "\\", "/"), "/")
				if rel != "" {
					cand := rel
					if !rootTarget {
						cand = target + "/" + rel
					}
					// 目录非法（空段 / 隐藏目录等）时回退到默认落点
					if d, derr := store.CleanDir(cand); derr == nil {
						dir = d
					}
				}
			}
			content, rerr := readParsedNote(parsedDir, it.NoteFile)
			if rerr != nil {
				r.Status = "error"
				r.Dir = dir
				r.Reason = "读取解析结果失败"
				rows = append(rows, r)
				continue
			}
			title := strings.TrimSpace(it.Title)
			if title == "" {
				title = store.DeriveTitle(content)
			}
			if title == "" {
				title = "无标题"
			}
			if taken[dir] == nil {
				taken[dir] = map[string]bool{}
			}
			finalTitle := title
			if taken[dir][finalTitle] {
				if conflict == "skip" {
					r.Status = "skipped"
					r.Reason = "已存在同名笔记"
					r.Dir = dir
					rows = append(rows, r)
					continue
				}
				for n := 2; ; n++ {
					cand := fmt.Sprintf("%s (%d)", title, n)
					if !taken[dir][cand] {
						finalTitle = cand
						break
					}
				}
			}
			// 批内也要互相避让：先占位，写盘失败再回滚不影响正确性（最坏是少用一个序号）
			taken[dir][finalTitle] = true

			resolved, imgUsed := resolveAssets(st, assetsDir, content, assetCache)
			r.Status = "created" // 待写盘确认
			r.Title = finalTitle
			r.Dir = dir
			r.Images = imgUsed
			pendingRow = append(pendingRow, len(rows))
			pendingImages = append(pendingImages, imgUsed)
			rows = append(rows, r)

			note := store.ImportNote{Dir: dir, Title: finalTitle, Content: resolved, Tags: it.Tags}
			if opt.KeepMtime {
				// 源时间缺失用当前时间；updated 早于 created 时用 created
				created := it.Created
				updated := it.Updated
				if created.IsZero() {
					created = time.Now()
				}
				if updated.IsZero() || updated.Before(created) {
					updated = created
				}
				note.Created = created
				note.Updated = updated
			}
			pendingNotes = append(pendingNotes, note)
		}

		if len(pendingNotes) > 0 {
			notes, errs := st.ImportNotes(pendingNotes)
			for i := range pendingNotes {
				rowIdx := pendingRow[i]
				if errs[i] != nil || notes[i] == nil {
					rows[rowIdx].Status = "error"
					rows[rowIdx].Reason = "写入失败"
					if errs[i] != nil {
						rows[rowIdx].Reason = "写入失败：" + errs[i].Error()
					}
					continue
				}
				rows[rowIdx].ID = notes[i].ID
				rows[rowIdx].Dir = notes[i].Dir
				rows[rowIdx].Title = notes[i].Title
				rows[rowIdx].Images = pendingImages[i]
				addOrder(rows[rowIdx])
			}
		}
		// 先报进度、再报结果：调用方通常在 OnResults 里落盘，这个顺序能让同一批的
		// 进度与结果一次写下去，不会出现「进度停了 / 进度与结果不一致」的错位。
		if hooks.OnProgress != nil {
			hooks.OnProgress(done, total, current)
		}
		if hooks.OnResults != nil && len(rows) > 0 {
			hooks.OnResults(rows)
		}
	}
	return nil
}

// readParsedNote 读回解析阶段的正文文件（noteFile 必须是我们自己生成的 notes/<idx>.md）。
func readParsedNote(parsedDir, noteFile string) (string, error) {
	noteFile = strings.TrimSpace(filepath.ToSlash(noteFile))
	if !reNoteFile.MatchString(noteFile) {
		return "", os.ErrNotExist
	}
	b, err := os.ReadFile(filepath.Join(parsedDir, filepath.FromSlash(noteFile)))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// resolveAssets 把正文里的 zfook-asset:// 图片占位符替换成真实附件地址，返回替换后的正文与用到的图片数。
// 资产从 parsed/assets 读出后存进 attachments/，同一个 key 在同一任务内只上传一次。
func resolveAssets(st *store.Store, assetsDir, content string, cache map[string]string) (string, int) {
	used := 0
	out := reAssetImage.ReplaceAllStringFunc(content, func(m string) string {
		sm := reAssetImage.FindStringSubmatch(m)
		alt := sm[1]
		key, err := url.PathUnescape(sm[2])
		if err != nil {
			return alt
		}
		if u, ok := cache[key]; ok {
			used++
			return "![" + alt + "](" + u + ")"
		}
		data, err := readAsset(assetsDir, key)
		if err != nil {
			if alt != "" {
				return alt
			}
			return "[图片]"
		}
		u, err := st.SaveUpload(path.Base(key), data)
		if err != nil {
			if alt != "" {
				return alt
			}
			return "[图片]"
		}
		cache[key] = u
		used++
		return "![" + alt + "](" + u + ")"
	})
	return out, used
}

// readAsset 从 parsed/assets 读一张图片。资产 key 是我们自己生成的 aN.ext，用白名单挡掉目录穿越。
func readAsset(assetsDir, key string) ([]byte, error) {
	key = strings.TrimSpace(key)
	if key == "" || !reAssetKey.MatchString(key) || strings.Contains(key, "..") {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(assetsDir, key))
}
