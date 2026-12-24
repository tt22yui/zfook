// Package importer 负责把外部笔记（OneNote / Markdown / TXT）解析成待导入条目，
// 以及把解析结果写成普通笔记。
//
// 流程分两步，中间产物全部落盘（不常驻内存，大笔记本也能边解析边释放）：
//  1. Parse：读 inputs/ 下的原件，正文写 parsed/notes/<idx>.md，图片写 parsed/assets/<key>，
//     条目元数据写 parsed/items.json。正文里的图片先用占位符 ![alt](zfook-asset://<key>) 表示，
//     落盘阶段再替换成真实附件地址。
//  2. Commit：按重名策略确定目录与标题，存附件、替换图片地址、批量写笔记。
package importer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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

const (
	FormatOne = "one"
	FormatMD  = "md"
	FormatTXT = "txt"
)

// 解析产物目录结构（相对 parsed/）。
const (
	ItemsFileName = "items.json"
	NotesSubDir   = "notes"
	AssetsSubDir  = "assets"
)

// ParsedItem 是一个待导入条目的元数据（写入 parsed/items.json）。
// 正文不含在这里，存在 parsed/<NoteFile> 里；图片用占位符引用 parsed/assets/<key>。
type ParsedItem struct {
	Index    int       `json:"index"`
	Source   string    `json:"source"` // 用户看到的来源（相对路径）
	Format   string    `json:"format"` // one | md | txt
	Title    string    `json:"title"`
	Dir      string    `json:"dir"` // 相对目录（保留结构时用），空表示直接放目标目录
	Chars    int       `json:"chars"`
	Images   int       `json:"images"`
	Tags     []string  `json:"tags,omitempty"`
	Status   string    `json:"status"` // ok | error
	Error    string    `json:"error,omitempty"`
	NoteFile string    `json:"noteFile"` // 相对 parsed/ 的正文文件，如 notes/0.md
	Size     int64     `json:"size"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
	Note     string    `json:"note,omitempty"` // 附加说明（如 TXT 编码）
}

// Progress 是解析阶段的进度（按输入文件计）。
type Progress struct {
	Done    int
	Total   int
	Current string // 当前文件名
	Message string
}

// ParseOptions 是解析阶段的输入。
type ParseOptions struct {
	InputsDir  string          // 上传原件目录（递归扫描）
	ParsedDir  string          // 解析产物目录
	Bridge     string          // one2html 可执行文件路径，空表示不可用
	Ctx        context.Context // 取消信号（解析 one2html 子进程时可中断）
	OnProgress func(Progress)  // 进度回调（可为 nil）
}

// Parse 逐文件解析 InputsDir 下的全部支持格式，把正文与图片写到 ParsedDir 并写 items.json。
// 单个文件/页面失败只把该条目标记为 error，不影响其它文件；ctx 取消时返回已解析的条目与 ctx 的错误。
func Parse(opt ParseOptions) ([]ParsedItem, error) {
	ctx := opt.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	s := &parseSession{
		ctx:        ctx,
		inputsDir:  opt.InputsDir,
		parsedDir:  opt.ParsedDir,
		notesDir:   filepath.Join(opt.ParsedDir, NotesSubDir),
		assetsDir:  filepath.Join(opt.ParsedDir, AssetsSubDir),
		bridge:     opt.Bridge,
		assetBySrc: map[string]string{},
	}
	for _, d := range []string{s.notesDir, s.assetsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}

	rels, err := scanInputs(opt.InputsDir)
	if err != nil {
		return nil, err
	}
	type noteFile struct {
		rel    string
		format string
	}
	var files []noteFile
	for _, rel := range rels {
		if format, ok := SupportedNoteExt(rel); ok {
			files = append(files, noteFile{rel: rel, format: format})
		}
	}

	total := len(files)
	report := func(done int, current string) {
		if opt.OnProgress != nil {
			opt.OnProgress(Progress{Done: done, Total: total, Current: current})
		}
	}
	report(0, "")
	for i, f := range files {
		if err := ctx.Err(); err != nil {
			return s.items, err
		}
		abs := filepath.Join(opt.InputsDir, filepath.FromSlash(f.rel))
		switch f.format {
		case FormatMD:
			s.parseMarkdown(f.rel, abs)
		case FormatTXT:
			s.parseTXT(f.rel, abs)
		case FormatOne:
			s.parseOne(f.rel, abs)
		}
		report(i+1, path.Base(f.rel))
	}
	if err := ctx.Err(); err != nil {
		return s.items, err
	}

	items := s.items
	if items == nil {
		items = []ParsedItem{}
	}
	b, err := json.MarshalIndent(items, "", " ")
	if err != nil {
		return items, err
	}
	if err := store.WriteFileAtomic(filepath.Join(opt.ParsedDir, ItemsFileName), append(b, '\n')); err != nil {
		return items, err
	}
	return items, nil
}

// ReadItems 读取 parsed/items.json 里的条目元数据（落盘阶段与重启续跑用）。
func ReadItems(parsedDir string) ([]ParsedItem, error) {
	b, err := os.ReadFile(filepath.Join(parsedDir, ItemsFileName))
	if err != nil {
		return nil, err
	}
	var items []ParsedItem
	if err := json.Unmarshal(b, &items); err != nil {
		return nil, err
	}
	if items == nil {
		items = []ParsedItem{}
	}
	return items, nil
}

// scanInputs 递归列出 InputsDir 下的文件（相对路径，/ 分隔，按路径排序）。
func scanInputs(dir string) ([]string, error) {
	if _, err := os.Stat(dir); err != nil {
		return nil, err
	}
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 单个条目读不了就跳过
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if _, ok := CleanRelPath(rel); ok {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// parseSession 是一次解析的运行状态：产物目录、资产命名与已解析条目。
type parseSession struct {
	ctx        context.Context
	inputsDir  string
	parsedDir  string
	notesDir   string
	assetsDir  string
	bridge     string
	items      []ParsedItem
	assetSeq   int
	assetBySrc map[string]string // 源标识 → 资产 key（同一张图被多处引用时复用）
}

// storeAsset 把一张图片写到 parsed/assets/<aN.ext>，返回资产 key。
// srcKey 标识图片来源（同一 srcKey 只落一份）。
func (s *parseSession) storeAsset(srcKey string, data []byte, nameForExt string) (string, error) {
	if k, ok := s.assetBySrc[srcKey]; ok {
		return k, nil
	}
	s.assetSeq++
	key := fmt.Sprintf("a%d%s", s.assetSeq, imageExt(nameForExt, data))
	// 资产文件名由我们自己生成（aN.ext），不含用户路径，杜绝目录穿越
	if err := os.WriteFile(filepath.Join(s.assetsDir, key), data, 0o600); err != nil {
		return "", err
	}
	s.assetBySrc[srcKey] = key
	return key, nil
}

// addItem 给条目分配序号、把正文写到 parsed/notes/<idx>.md，并登记到 items 里。
func (s *parseSession) addItem(it ParsedItem, content string) {
	idx := len(s.items)
	it.Index = idx
	if it.Status == "" {
		it.Status = "ok"
	}
	name := fmt.Sprintf("%d.md", idx)
	it.NoteFile = path.Join(NotesSubDir, name)
	if err := os.WriteFile(filepath.Join(s.notesDir, name), []byte(content), 0o600); err != nil {
		it.Status = "error"
		it.Error = "写入解析结果失败"
	}
	s.items = append(s.items, it)
}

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
		if !validPathSegment(seg) {
			return "", false
		}
	}
	return p, true
}

// validPathSegment 挡掉不能落盘的段名：冒号（Windows 盘符 `C:` / NTFS 备用数据流 `a:b`）、
// `< > " | ? *`、控制字符，以及 Windows 会悄悄抹掉的段尾空格与点（否则落盘名与记录不一致）。
func validPathSegment(seg string) bool {
	if strings.ContainsAny(seg, `:<>"|?*`) {
		return false
	}
	for _, r := range seg {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	if strings.HasSuffix(seg, " ") || strings.HasSuffix(seg, ".") {
		return false
	}
	return true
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

// parseMarkdown 解析一个 .md：front matter 的 title/tags/时间保留，相对路径图片从 inputs 复制成资产。
func (s *parseSession) parseMarkdown(rel, abs string) {
	data, err := os.ReadFile(abs)
	if err != nil {
		s.addItem(ParsedItem{Source: rel, Format: FormatMD, Title: stemTitle(rel), Status: "error", Error: "读取文件失败"}, "")
		return
	}
	baseDir := path.Dir(rel)
	if baseDir == "." {
		baseDir = ""
	}
	bodyRaw := strings.TrimPrefix(string(data), "\uFEFF")
	fm, body := parseLocalFrontMatter(bodyRaw)
	body = strings.ReplaceAll(body, "\r\n", "\n")

	used := map[string]bool{}
	var order []string
	content := reMDImage.ReplaceAllStringFunc(body, func(m string) string {
		sm := reMDImage.FindStringSubmatch(m)
		alt := sm[1]
		target := strings.Trim(sm[2], "<>")
		key, ok := s.resolveLocalAsset(baseDir, target)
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
	item := ParsedItem{
		Source:  rel,
		Format:  FormatMD,
		Title:   title,
		Dir:     baseDir,
		Chars:   store.Words(content),
		Images:  len(order),
		Tags:    fm.Tags,
		Size:    int64(len(data)),
		Created: fm.Created,
		Updated: fm.Updated,
	}
	if strings.TrimSpace(content) == "" {
		item.Status = "error"
		item.Error = "内容为空"
	} else {
		item.Status = "ok"
	}
	s.addItem(item, content)
}

// resolveLocalAsset 把 Markdown 里的相对图片路径解析成 inputs 里的真实文件，并复制成资产返回 key。
func (s *parseSession) resolveLocalAsset(baseDir, ref string) (string, bool) {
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
		c = strings.TrimPrefix(c, "/")
		key := path.Clean(path.Join(baseDir, c))
		if key == "" || key == "." || key == ".." || strings.HasPrefix(key, "../") {
			continue
		}
		if _, ok := CleanRelPath(key); !ok {
			continue
		}
		if !IsAssetExt(key) {
			continue
		}
		full := filepath.Join(s.inputsDir, filepath.FromSlash(key))
		info, err := os.Stat(full)
		if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxAssetBytes {
			continue
		}
		raw, err := os.ReadFile(full)
		if err != nil || !isSupportedImage(raw) {
			continue
		}
		assetKey, err := s.storeAsset("in:"+key, raw, key)
		if err != nil {
			continue
		}
		return assetKey, true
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

func (s *parseSession) parseTXT(rel, abs string) {
	data, err := os.ReadFile(abs)
	if err != nil {
		s.addItem(ParsedItem{Source: rel, Format: FormatTXT, Title: stemTitle(rel), Status: "error", Error: "读取文件失败"}, "")
		return
	}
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
	dir := path.Dir(rel)
	if dir == "." {
		dir = ""
	}
	item := ParsedItem{
		Source: rel,
		Format: FormatTXT,
		Title:  title,
		Dir:    dir,
		Chars:  store.Words(content),
		Size:   int64(len(data)),
		Note:   enc,
	}
	if strings.TrimSpace(content) == "" {
		item.Status = "error"
		item.Error = "内容为空"
	} else {
		item.Status = "ok"
	}
	s.addItem(item, content)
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

/* ---------------- 图片类型 ---------------- */

// isSupportedImage 与 store.SaveUpload 的类型校验保持一致（png / jpeg / gif / webp）。
func isSupportedImage(data []byte) bool {
	switch http.DetectContentType(data) {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// imageExt 决定资产后缀：优先用原文件名后缀，其次按内容嗅探，最后兜底 .png。
func imageExt(name string, data []byte) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".png":
		return ".png"
	case ".jpg", ".jpeg":
		return ".jpg"
	case ".gif":
		return ".gif"
	case ".webp":
		return ".webp"
	}
	switch http.DetectContentType(data) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	}
	return ".png"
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
