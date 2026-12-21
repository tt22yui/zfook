package store

import (
	"regexp"
	"strings"
	"time"
)

// NoteMeta 是列表 / 目录树里用的轻量信息（不含正文）。Dir 是 manifest 里笔记所属的目录。
type NoteMeta struct {
	ID        string     `json:"id"`
	Dir       string     `json:"dir"`
	Title     string     `json:"title"`
	Tags      []string   `json:"tags"`
	Created   time.Time  `json:"created"`
	Updated   time.Time  `json:"updated"`
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
	Words     int        `json:"words"`
}

// Note 是单篇笔记的完整内容。Content 不含 front matter，Dir 是 manifest 里所属目录。
type Note struct {
	ID        string     `json:"id"`
	Dir       string     `json:"dir"`
	Title     string     `json:"title"`
	Content   string     `json:"content"`
	Tags      []string   `json:"tags"`
	Created   time.Time  `json:"created"`
	Updated   time.Time  `json:"updated"`
	DeletedAt *time.Time `json:"deletedAt,omitempty"`
}

// Meta 从笔记派生列表展示所需字段。
func (n *Note) Meta() NoteMeta {
	return NoteMeta{
		ID:        n.ID,
		Dir:       n.Dir,
		Title:     EffectiveTitle(n.Title, n.Content),
		Tags:      n.Tags,
		Created:   n.Created,
		Updated:   n.Updated,
		DeletedAt: n.DeletedAt,
		Words:     Words(n.Content),
	}
}

var (
	reHeadMark  = regexp.MustCompile(`^#{1,6}\s+`)
	reQuoteMark = regexp.MustCompile(`^>\s?`)
	reListMark  = regexp.MustCompile(`^([-*+]|\d+\.)\s+(?:\[[ xX]\]\s*)?`)
	reLink      = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	reBold      = regexp.MustCompile(`\*\*([^*]*)\*\*`)
	reItalic    = regexp.MustCompile(`\*([^*]*)\*`)
	reStrike    = regexp.MustCompile(`~~([^~]*)~~`)
	reCode      = regexp.MustCompile("`([^`]*)`")
	reTagInline = regexp.MustCompile(`(?:^|[\s(（>：:])#([\p{L}\p{N}_\-]+)`)
	reWord      = regexp.MustCompile(`\s+`)
)

// TitleOf 取正文第一个非空行，剥掉 Markdown 标记后的纯文本。
func TitleOf(content string) string {
	var first string
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			first = t
			break
		}
	}
	if first == "" {
		return "无标题"
	}
	p := first
	p = reHeadMark.ReplaceAllString(p, "")
	p = reQuoteMark.ReplaceAllString(p, "")
	p = reListMark.ReplaceAllString(p, "")
	p = reLink.ReplaceAllString(p, "$1")
	p = reBold.ReplaceAllString(p, "$1")
	p = reItalic.ReplaceAllString(p, "$1")
	p = reStrike.ReplaceAllString(p, "$1")
	p = reCode.ReplaceAllString(p, "$1")
	p = strings.TrimSpace(p)
	if p == "" {
		return "无标题"
	}
	return p
}

// TitleMaxRunes 标题为空时从正文首行回填的最大字符数。
const TitleMaxRunes = 30

// cleanTitle 把标题归一为单行纯文本（去首尾空白、换行压成空格）。
func cleanTitle(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

// DeriveTitle 标题为空时的回退：取正文第一个非空行剥掉 Markdown 标记后的前 30 个字符。
func DeriveTitle(content string) string {
	p := TitleOf(content)
	if p == "无标题" {
		return p
	}
	rs := []rune(p)
	if len(rs) > TitleMaxRunes {
		rs = rs[:TitleMaxRunes]
	}
	return string(rs)
}

// EffectiveTitle 优先用已存标题，标题为空时回退到正文首行前 30 个字符。
func EffectiveTitle(stored, content string) string {
	if t := cleanTitle(stored); t != "" {
		return t
	}
	return DeriveTitle(content)
}

// Words 统计正文字数（去掉空白后的字符数）。
func Words(content string) int {
	return len([]rune(reWord.ReplaceAllString(content, "")))
}

// sanitizeTag 清洗单个标签值：去掉控制字符（含 \r \n \t）与会被 front matter
// 解析当成分隔符的 `,` `[` `]`，再去掉首尾空白、前导 `#` 与外层引号。
// 清洗后为空返回 ""（调用方直接丢弃）。返回非空结果一定可以安全写进
// `tags: [a, b]` 而不会破坏 front matter（换行会让「---」提前闭合）。
func sanitizeTag(t string) string {
	t = strings.TrimSpace(t)
	if t == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(t))
	for _, c := range t {
		switch {
		case c < 0x20 || c == 0x7f: // 控制字符（\r \n \t 都在内）
			continue
		case c == ',' || c == '[' || c == ']':
			continue
		default:
			b.WriteRune(c)
		}
	}
	out := strings.TrimSpace(b.String())
	out = strings.TrimSpace(strings.TrimLeft(out, "#"))
	out = strings.TrimSpace(strings.Trim(out, `"'`))
	return out
}

// InlineTags 只从正文里提取 #标签（去重，保持出现顺序）。
func InlineTags(content string) []string {
	out := make([]string, 0)
	seen := map[string]bool{}
	for _, m := range reTagInline.FindAllStringSubmatch(content, -1) {
		if len(m) <= 1 {
			continue
		}
		t := sanitizeTag(m[1])
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// ExtractTags 从正文里提取 #标签，与 front matter 里的标签取并集去重。
// 两侧的标签都先过 sanitizeTag：手写的 front matter 或直接走 API 传进来的
// 标签可能带换行 / 逗号 / 方括号，不清掉会把整份 front matter 写坏。
func ExtractTags(content string, fmTags []string) []string {
	out := make([]string, 0, len(fmTags)+2)
	seen := map[string]bool{}
	add := func(t string) {
		t = sanitizeTag(t)
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		out = append(out, t)
	}
	for _, t := range fmTags {
		add(t)
	}
	for _, t := range InlineTags(content) {
		add(t)
	}
	return out
}
