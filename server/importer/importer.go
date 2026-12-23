// Package importer 负责把外部笔记（OneNote / Markdown / TXT）解析成待导入条目，
// 以及把用户确认后的条目写成普通笔记。
//
// 两阶段：Analyze 只解析、不落盘（附件也不写）；Commit 才写附件与笔记。
// 图片在解析阶段先以占位符 ![alt](zfook-asset://<urlencoded-key>) 表示，
// Commit 时统一存进 attachments/ 并替换成可访问地址。
package importer

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"github.com/tt22yui/zfook/store"
)

// InputFile 是前端上传的一个文件；Path 为相对路径（保留文件夹结构，用 / 分隔）。
type InputFile struct {
	Path string
	Data []byte
}

// Item 是一个待导入条目（通常对应一篇笔记）。Status 为 ok / error。
type Item struct {
	Source string   `json:"source"`
	Format string   `json:"format"` // one | md | txt
	Title  string   `json:"title"`
	Dir    string   `json:"dir"` // 相对目录（保留结构时用），空表示直接放目标目录
	Chars  int      `json:"chars"`
	Images int      `json:"images"`
	Tags   []string `json:"tags,omitempty"`
	Status string   `json:"status"`
	Error  string   `json:"error,omitempty"`
	Size   int      `json:"size"`
	Note   string   `json:"note,omitempty"` // 附加说明（如 TXT 编码）

	Content string    `json:"-"`
	Created time.Time `json:"-"`
	Updated time.Time `json:"-"`
	assets  []string  // 本条引用到的附件 key（去重）
}

// Result 是一次解析的完整结果，会话期间常驻内存直到 Commit 或过期。
type Result struct {
	Items    []Item
	Assets   map[string][]byte
	Ignored  int
	TempDirs []string
}

// Cleanup 删除解析阶段产生的临时目录。
func (r *Result) Cleanup() {
	if r == nil {
		return
	}
	for _, d := range r.TempDirs {
		_ = os.RemoveAll(d)
	}
	r.TempDirs = nil
}

const (
	FormatOne = "one"
	FormatMD  = "md"
	FormatTXT = "txt"
)

// SupportedNoteExt 判断是否为可导入的笔记后缀，并返回对应格式。
func SupportedNoteExt(name string) (string, bool) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown":
		return FormatMD, true
	case ".txt":
		return FormatTXT, true
	case ".one", ".onepkg":
		return FormatOne, true
	}
	return "", false
}

// IsAssetExt 判断是否为需要随 Markdown 一起上传的本地图片。
func IsAssetExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

// CleanRelPath 归一化上传时的相对路径；隐藏目录/文件（.obsidian 等）与非法路径返回 false。
func CleanRelPath(p string) (string, bool) {
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimSpace(p)
	for strings.HasPrefix(p, "./") || strings.HasPrefix(p, "/") {
		p = strings.TrimPrefix(strings.TrimPrefix(p, "./"), "/")
	}
	p = path.Clean(p)
	if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "../") || strings.HasPrefix(p, "/") {
		return "", false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") || seg == "__MACOSX" {
			return "", false
		}
	}
	return p, true
}

// Analyze 解析一批上传文件。单个文件失败只标记该条目为 error，不影响其它文件。
// one2html 是 OneNote 解析器可执行文件路径，空表示不可用。
func Analyze(files []InputFile, one2html string) *Result {
	res := &Result{Assets: map[string][]byte{}}
	// 先登记所有图片附件（Markdown 的相对路径图片可能先于/后于 md 文件上传）
	type normFile struct {
		rel  string
		data []byte
	}
	var notes []normFile
	for _, f := range files {
		rel, ok := CleanRelPath(f.Path)
		if !ok {
			res.Ignored++
			continue
		}
		if IsAssetExt(rel) {
			if len(f.Data) > 0 && len(f.Data) <= maxAssetBytes {
				res.Assets[rel] = f.Data
			}
			continue
		}
		if _, ok := SupportedNoteExt(rel); !ok {
			res.Ignored++
			continue
		}
		notes = append(notes, normFile{rel: rel, data: f.Data})
	}
	// 稳定排序：同一目录下的 md/txt 按路径排序，结果可预期
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].rel < notes[j].rel })

	usedAssets := map[string]bool{}
	for _, nf := range notes {
		format, _ := SupportedNoteExt(nf.rel)
		switch format {
		case FormatMD:
			items, keys := parseMarkdownItem(nf.rel, nf.data, res.Assets)
			for _, k := range keys {
				usedAssets[k] = true
			}
			res.Items = append(res.Items, items...)
		case FormatTXT:
			res.Items = append(res.Items, parseTXTItem(nf.rel, nf.data))
		case FormatOne:
			res.Items = append(res.Items, parseOneFile(nf.rel, nf.data, one2html, res, usedAssets)...)
		}
	}
	// 只保留被引用到的附件，避免把无关图片常驻内存
	for k := range res.Assets {
		if !usedAssets[k] {
			delete(res.Assets, k)
		}
	}
	if res.Items == nil {
		res.Items = []Item{}
	}
	return res
}

// maxAssetBytes 与 store.SaveUpload 的单张图片上限保持一致。
const maxAssetBytes = 20 << 20

/* ---------------- 资产占位符 ---------------- */

const assetScheme = "zfook-asset://"

func assetPlaceholder(key string) string {
	return assetScheme + url.PathEscape(key)
}

var reAssetImage = regexp.MustCompile(`!\[([^\]]*)\]\(zfook-asset://([^)\s"]+)\)`)

/* ---------------- Markdown ---------------- */

var (
	reMDImage = regexp.MustCompile(`!\[([^\]]*)\]\(\s*(<[^>\n]+>|[^)\s]+)(?:\s+[^)]*)?\)`)
)

type fmData struct {
	Title   string
	Tags    []string
	Created time.Time
	Updated time.Time
}

// parseLocalFrontMatter 读取笔记的 YAML 极简 front matter（与 store 的写法兼容）。
func parseLocalFrontMatter(raw string) (fmData, string) {
	var fm fmData
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(raw, "---\n") {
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
		case "title":
			fm.Title = strings.Trim(v, `"'`)
		case "tags":
			v = strings.TrimPrefix(v, "[")
			v = strings.TrimSuffix(v, "]")
			for _, p := range strings.Split(v, ",") {
				p = strings.Trim(strings.TrimSpace(p), `"'`)
				p = strings.TrimPrefix(p, "#")
				if p != "" {
					fm.Tags = append(fm.Tags, p)
				}
			}
		case "created":
			if t, err := parseFlexTime(v); err == nil {
				fm.Created = t
			}
		case "updated":
			if t, err := parseFlexTime(v); err == nil {
				fm.Updated = t
			}
		}
	}
	return fm, body
}

func parseFlexTime(v string) (time.Time, error) {
	v = strings.Trim(v, `"'`)
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", v, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("invalid time")
}

func parseMarkdownItem(rel string, data []byte, assets map[string][]byte) ([]Item, []string) {
	src := rel
	bodyRaw := strings.TrimPrefix(string(data), "\uFEFF")
	fm, body := parseLocalFrontMatter(bodyRaw)
	body = strings.ReplaceAll(body, "\r\n", "\n")
	baseDir := path.Dir(rel)
	if baseDir == "." {
		baseDir = ""
	}
	used := map[string]bool{}
	var order []string
	content := reMDImage.ReplaceAllStringFunc(body, func(m string) string {
		sm := reMDImage.FindStringSubmatch(m)
		alt := sm[1]
		target := strings.Trim(sm[2], "<>")
		key, ok := resolveMDRef(baseDir, target, assets)
		if !ok {
			return m
		}
		if !used[key] {
			used[key] = true
			order = append(order, key)
		}
		return "![" + alt + "](" + assetPlaceholder(key) + ")"
	})

	title := strings.TrimSpace(fm.Title)
	if title == "" {
		title = store.DeriveTitle(content)
		if title == "" || title == "无标题" {
			title = stemTitle(rel)
		}
	}
	item := Item{
		Source:  src,
		Format:  FormatMD,
		Title:   title,
		Dir:     baseDir,
		Chars:   store.Words(content),
		Images:  len(order),
		Tags:    fm.Tags,
		Size:    len(data),
		Created: fm.Created,
		Updated: fm.Updated,
	}
	if strings.TrimSpace(content) == "" {
		item.Status = "error"
		item.Error = "内容为空"
	} else {
		item.Status = "ok"
	}
	item.Content = content
	item.assets = order
	return []Item{item}, order
}

// resolveMDRef 把 Markdown 里的相对图片路径解析为上传集合中的附件 key。
func resolveMDRef(baseDir, ref string, assets map[string][]byte) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false
	}
	lower := strings.ToLower(ref)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "//") || strings.HasPrefix(ref, "#") {
		return "", false
	}
	if i := strings.IndexAny(ref, "?#"); i >= 0 {
		ref = ref[:i]
	}
	cands := []string{ref}
	if dec, err := url.PathUnescape(ref); err == nil && dec != ref {
		cands = append(cands, dec)
	}
	for _, c := range cands {
		c = strings.ReplaceAll(c, "\\", "/")
		if strings.HasPrefix(c, "/") {
			c = strings.TrimPrefix(c, "/")
		}
		key := path.Clean(path.Join(baseDir, c))
		if strings.HasPrefix(key, "../") || key == ".." {
			continue
		}
		if _, ok := assets[key]; ok {
			return key, true
		}
	}
	return "", false
}

func stemTitle(rel string) string {
	base := path.Base(rel)
	ext := path.Ext(base)
	if ext != "" {
		base = strings.TrimSuffix(base, ext)
	}
	base = strings.TrimSpace(base)
	if base == "" {
		return "无标题"
	}
	return base
}

/* ---------------- TXT ---------------- */

func parseTXTItem(rel string, data []byte) Item {
	src := rel
	text, enc := decodeText(data)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	content, firstLine := txtToMarkdown(text)
	title := firstLine
	if title == "" {
		title = stemTitle(rel)
	}
	if r := []rune(title); len(r) > 80 {
		title = string(r[:80])
	}
	item := Item{
		Source:  src,
		Format:  FormatTXT,
		Title:   title,
		Dir:     path.Dir(rel),
		Chars:   store.Words(content),
		Size:    len(data),
		Note:    enc,
		Content: content,
	}
	if item.Dir == "." {
		item.Dir = ""
	}
	if strings.TrimSpace(content) == "" {
		item.Status = "error"
		item.Error = "内容为空"
	} else {
		item.Status = "ok"
	}
	return item
}

// decodeText 依次尝试 UTF-8（含 BOM）与 GB18030；都失败则退回 UTF-8 容错替换。
func decodeText(data []byte) (string, string) {
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		data = data[3:]
		if utf8.Valid(data) {
			return string(data), "UTF-8 BOM"
		}
	}
	if utf8.Valid(data) {
		return string(data), "UTF-8"
	}
	if dec, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), data); err == nil && utf8.Valid(dec) {
		return string(dec), "GB18030"
	}
	return strings.ToValidUTF8(string(data), "\uFFFD"), "UTF-8（容错）"
}

// txtToMarkdown 空行分段，段内换行保留为硬换行（行尾两个空格）；返回正文与首个非空行。
func txtToMarkdown(text string) (string, string) {
	lines := strings.Split(text, "\n")
	firstLine := ""
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			firstLine = collapseSpaces(t)
			break
		}
	}
	var paras []string
	var cur []string
	flush := func() {
		if len(cur) == 0 {
			return
		}
		para := strings.Join(cur, "  \n")
		paras = append(paras, para)
		cur = cur[:0]
	}
	for _, l := range lines {
		l = strings.TrimRight(l, " \t")
		if strings.TrimSpace(l) == "" {
			flush()
			continue
		}
		cur = append(cur, l)
	}
	flush()
	return strings.Join(paras, "\n\n"), firstLine
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

/* ---------------- OneNote 解析器定位 ---------------- */

// BridgeName 是 OneNote 解析器可执行文件名。
func BridgeName() string {
	if os.PathSeparator == '\\' {
		return "one2html.exe"
	}
	return "one2html"
}

// FindBridge 定位 one2html：环境变量 ZFOOK_ONE2HTML > 可执行文件同目录 > 当前目录 > PATH。
func FindBridge() string {
	if p := strings.TrimSpace(os.Getenv("ZFOOK_ONE2HTML")); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	name := BridgeName()
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs, wd)
	}
	for _, d := range dirs {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}
