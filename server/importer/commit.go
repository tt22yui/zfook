package importer

import (
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/tt22yui/zfook/store"
)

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

// Commit 把解析结果写成普通笔记：先按重名策略确定标题与目录，再存附件、替换图片地址、落盘。
func Commit(st *store.Store, res *Result, opt CommitOptions) ([]CommitResult, CommitSummary, error) {
	conflict := opt.Conflict
	if conflict != "skip" {
		conflict = "rename"
	}
	target, err := store.CleanDir(opt.TargetDir)
	if err != nil {
		return nil, CommitSummary{}, err
	}
	if target == "" {
		target = "inbox"
	}
	if _, err := st.CreateDir(target); err != nil {
		return nil, CommitSummary{}, err
	}

	// 目标目录下已有的标题（含目录内的）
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

	assetCache := map[string]string{} // key -> /attachments/...
	var results []CommitResult
	var sum CommitSummary

	for i := range res.Items {
		it := &res.Items[i]
		r := CommitResult{Index: i, Title: it.Title}
		if it.Status != "ok" {
			r.Status = "error"
			r.Reason = it.Error
			if r.Reason == "" {
				r.Reason = "解析失败"
			}
			sum.Failed++
			results = append(results, r)
			continue
		}
		dir := target
		if opt.KeepDirs && it.Dir != "" {
			if d, err := store.CleanDir(target + "/" + it.Dir); err == nil {
				dir = d
			}
		}
		title := strings.TrimSpace(it.Title)
		if title == "" {
			title = store.DeriveTitle(it.Content)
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
				sum.Skipped++
				results = append(results, r)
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

		content, imgUsed := resolveAssets(st, it.Content, res.Assets, assetCache)
		note, err := st.CreateNote(dir, content, it.Tags, finalTitle)
		if err != nil {
			r.Status = "error"
			r.Dir = dir
			r.Reason = "写入失败：" + err.Error()
			sum.Failed++
			results = append(results, r)
			continue
		}
		taken[dir][finalTitle] = true
		if opt.KeepMtime && !it.Created.IsZero() {
			created := it.Created
			updated := it.Updated
			if updated.IsZero() || updated.Before(created) {
				updated = created
			}
			if _, err := st.SetNoteTimes(note.ID, created, updated); err == nil {
				note.Created = created
				note.Updated = updated
			}
		}
		r.Status = "created"
		r.ID = note.ID
		r.Title = finalTitle
		r.Dir = dir
		r.Images = imgUsed
		sum.Imported++
		results = append(results, r)
	}
	return results, sum, nil
}

// resolveAssets 把正文里的 zfook-asset:// 图片占位符替换成真实附件地址，返回替换后的正文与用到的图片数。
func resolveAssets(st *store.Store, content string, assets map[string][]byte, cache map[string]string) (string, int) {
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
		data, ok := assets[key]
		if !ok {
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

// EffectiveTitle 暴露给 API 预览用的标题兜底（与 Commit 的规则保持一致）。
func EffectiveTitle(it *Item) string {
	t := strings.TrimSpace(it.Title)
	if t != "" {
		return t
	}
	if strings.TrimSpace(it.Content) != "" {
		return store.DeriveTitle(it.Content)
	}
	return "无标题"
}
