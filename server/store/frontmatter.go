package store

import (
	"fmt"
	"strings"
	"time"
)

// frontMatter 是文件头 YAML 的极简子集（tags / title / 时间戳 / 回收站标记）。
type frontMatter struct {
	Tags      []string
	Title     string
	Created   time.Time
	Updated   time.Time
	DeletedAt *time.Time
	HasFM     bool
}

// splitFrontMatter 把文件内容拆成 front matter 与正文。
// 没有 front matter 时返回 HasFM=false，body 为原文。
func splitFrontMatter(raw string) (frontMatter, string) {
	var fm frontMatter
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(raw, "---\n") && raw != "---" {
		return fm, raw
	}
	rest := raw[len("---\n"):]
	idx := strings.Index(rest, "\n---\n")
	endLen := len("\n---\n")
	if idx < 0 {
		if strings.HasSuffix(rest, "\n---") {
			idx = len(rest) - len("\n---")
			endLen = len("\n---")
		} else {
			return fm, raw
		}
	}
	header := rest[:idx]
	body := rest[idx+endLen:]
	fm.HasFM = true
	for _, line := range strings.Split(header, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "tags":
			fm.Tags = parseTagList(v)
		case "title":
			fm.Title = v
		case "created":
			if t, err := parseFMTime(v); err == nil {
				fm.Created = t
			}
		case "updated":
			if t, err := parseFMTime(v); err == nil {
				fm.Updated = t
			}
		case "deleted":
			if t, err := parseFMTime(v); err == nil {
				fm.DeletedAt = &t
			}
		}
	}
	return fm, body
}

func parseTagList(v string) []string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "[")
	v = strings.TrimSuffix(v, "]")
	if strings.TrimSpace(v) == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		p = strings.Trim(p, `"'`)
		p = strings.TrimPrefix(p, "#")
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func parseFMTime(v string) (time.Time, error) {
	v = strings.Trim(v, `"'`)
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", v, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("invalid time %q", v)
}

// serialize 把 front matter 与正文拼回文件内容。
// 正文原样保留（除 \r\n 归一为 \n 外不做任何规范化）。
func (fm frontMatter) serialize(body string) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("tags: [")
	first := true
	for _, t := range fm.Tags {
		// 兜底再清洗一次：调用方可能绕过 ExtractTags 直接塞标签进来，
		// 而换行 / 逗号会把 `tags: [...]` 这行写坏，进而截断正文。
		st := sanitizeTag(t)
		if st == "" {
			continue
		}
		if !first {
			b.WriteString(", ")
		}
		first = false
		b.WriteString(st)
	}
	b.WriteString("]\n")
	if t := cleanTitle(fm.Title); t != "" {
		b.WriteString("title: " + t + "\n")
	}
	if !fm.Created.IsZero() {
		b.WriteString("created: " + fm.Created.Format(time.RFC3339) + "\n")
	}
	if !fm.Updated.IsZero() {
		b.WriteString("updated: " + fm.Updated.Format(time.RFC3339) + "\n")
	}
	if fm.DeletedAt != nil {
		b.WriteString("deleted: " + fm.DeletedAt.Format(time.RFC3339) + "\n")
	}
	b.WriteString("---\n")
	b.WriteString(strings.TrimSuffix(body, "\n"))
	if strings.HasSuffix(body, "\n") && body != "" {
		// 保留原文末尾换行
		b.WriteString("\n")
	}
	return b.String()
}
