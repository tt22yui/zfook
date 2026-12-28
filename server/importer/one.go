package importer

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const one2htmlTimeout = 180 * time.Second

// parseOne 解析一个 .one / .onepkg 输入文件（abs 是 inputs 里的真实文件）。
// .one 直接交给 one2html（用原件路径，不复制内容）。
// .onepkg 只用 CAB 目录项判断有没有 .onetoc2：有则把原包直接交给 one2html 按笔记本解析；
// 只有 .one 的单分区包（OneNote「导出 → OneNote 包」常见产物）逐节流式解包到临时目录解析，
// 每节解析完立刻删临时目录。
// 解析失败的输入写成 error 条目，不打断同批其它文件。
func (s *parseSession) parseOne(rel, abs string) {
	fail := func(msg string) {
		s.addItem(ParsedItem{
			Source: rel, Format: FormatOne, Title: stemTitle(rel), Status: "error", Error: msg,
		}, "")
	}
	info, err := os.Stat(abs)
	if err != nil {
		fail("读取文件失败")
		return
	}
	if info.Size() == 0 {
		fail("文件为空")
		return
	}
	base := path.Base(rel)
	if s.bridge == "" {
		s.addItem(ParsedItem{
			Source: rel, Format: FormatOne, Title: stemTitle(base), Size: info.Size(),
			Status: "error", Error: "OneNote 解析组件不可用（未找到 one2html）",
		}, "")
		return
	}
	if !strings.EqualFold(path.Ext(base), ".onepkg") {
		s.convertOneFile(rel, abs, info.Size())
		return
	}

	pkg, err := openPackage(abs)
	if err != nil {
		fail("OneNote 解析失败：" + err.Error())
		return
	}
	defer pkg.Close()
	if pkg.HasTOC() {
		// 整本笔记本包：直接把原包路径交给 one2html（一个条目都不解进内存）
		s.convertOneFile(rel, abs, info.Size())
		return
	}
	sections := pkg.Sections()
	if len(sections) == 0 {
		fail("OneNote 解析失败：包内没有 .one 或 .onetoc2 文件")
		return
	}
	for _, sec := range sections {
		if s.ctx.Err() != nil {
			return // 取消：剩下的节不再解析
		}
		tmp, err := os.MkdirTemp("", "zfook-onepkg-*")
		if err != nil {
			fail("创建临时目录失败：" + err.Error())
			return
		}
		dst := filepath.Join(tmp, sectionFileName(sec.name))
		err = pkg.Extract(sec, dst)
		if err != nil {
			_ = os.RemoveAll(tmp)
			s.addItem(ParsedItem{
				Source: rel, Format: FormatOne, Title: stemTitle(sec.name), Status: "error",
				Error: "解包失败：" + err.Error(),
			}, "")
			continue
		}
		var size int64
		if st, err := os.Stat(dst); err == nil {
			size = st.Size()
		}
		s.convertOneFile(rel, dst, size)
		// 这一节的临时文件用完立刻删，不累积
		_ = os.RemoveAll(tmp)
	}
}

// onePageFile 是 one2html 输出目录里的一个 HTML 文件。
type onePageFile struct {
	abs string // 磁盘绝对路径
	rel string // 相对输出根目录，/ 分隔
	key string // rel 小写，用于与目录页 href（不区分大小写）匹配
}

// oneOutputOrder 从 one2html 产出的目录页（带 <nav> 的 HTML）提取 OneNote 原始顺序：
// 返回每个页面 key 的顺序序号（越小越靠前），以及目录页集合。
// 目录页里的 href 是相对该目录页所在目录的百分号编码路径（分隔符可能是 \），
// 整本笔记本包的顶层目录页指向节目录页，节目录页再指向各页面，按链接深度优先展开即为原顺序。
// 没被任何目录页覆盖到的页面按路径序排在最后。
func oneOutputOrder(pages []onePageFile) (map[string]int, map[string]bool) {
	tocs := map[string]bool{}
	linksByTOC := map[string][]string{}
	for _, pf := range pages {
		raw, err := os.ReadFile(pf.abs)
		if err != nil || !bytes.Contains(raw, []byte("<nav")) {
			continue
		}
		doc, err := html.Parse(strings.NewReader(string(raw)))
		if err != nil {
			continue
		}
		hrefs, ok := oneNavLinks(doc)
		if !ok {
			continue
		}
		tocs[pf.key] = true
		var links []string
		for _, h := range hrefs {
			if target := oneResolveLink(pf.rel, h); target != "" {
				links = append(links, strings.ToLower(target))
			}
		}
		linksByTOC[pf.key] = links
	}

	pageKeys := make(map[string]bool, len(pages))
	for _, pf := range pages {
		pageKeys[pf.key] = true
	}
	referenced := map[string]bool{}
	for _, links := range linksByTOC {
		for _, k := range links {
			if tocs[k] {
				referenced[k] = true
			}
		}
	}
	rank := make(map[string]int, len(pages))
	next := 0
	visited := map[string]bool{}
	var walk func(tocKey string)
	walk = func(tocKey string) {
		if visited[tocKey] {
			return
		}
		visited[tocKey] = true
		for _, target := range linksByTOC[tocKey] {
			if tocs[target] {
				walk(target)
				continue
			}
			if !pageKeys[target] {
				continue
			}
			if _, done := rank[target]; !done {
				rank[target] = next
				next++
			}
		}
	}
	// 入口目录页：不被其它目录页指向的那些（正常只有顶层一个）；按路径序保证确定性
	for _, pf := range pages {
		if tocs[pf.key] && !referenced[pf.key] {
			walk(pf.key)
		}
	}
	// 兜底：目录页未覆盖的页面、以及目录页自身，按路径序补在末尾（目录页随后会被跳过）
	for _, pf := range pages {
		if _, ok := rank[pf.key]; ok {
			continue
		}
		rank[pf.key] = next
		next++
	}
	return rank, tocs
}

// oneNavLinks 取文档里第一个 <nav> 内所有 <a href> 的顺序；没有 <nav> 时 ok 为 false。
func oneNavLinks(doc *html.Node) (hrefs []string, ok bool) {
	nav := findHTMLNode(doc, "nav")
	if nav == nil {
		return nil, false
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "a" {
			if h := strings.TrimSpace(attrVal(n, "href")); h != "" {
				hrefs = append(hrefs, h)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(nav)
	return hrefs, true
}

// oneResolveLink 把目录页里的 href 解析成相对输出根目录的路径（/ 分隔）。
// 解码百分号编码、把 \ 归一成 /，相对目录页所在目录拼接；越界或外部链接返回空。
func oneResolveLink(tocRel, href string) string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(href, "/") {
		return ""
	}
	if i := strings.IndexAny(href, "?#"); i >= 0 {
		href = href[:i]
	}
	if dec, err := url.PathUnescape(href); err == nil {
		href = dec
	}
	if strings.Contains(href, "://") {
		return ""
	}
	href = strings.ReplaceAll(href, "\\", "/")
	if href == "" || strings.HasPrefix(href, "/") {
		return ""
	}
	dir := path.Dir(tocRel)
	if dir == "." {
		dir = ""
	}
	target := path.Clean(path.Join(dir, href))
	if target == "." || target == ".." || strings.HasPrefix(target, "../") {
		return ""
	}
	return target
}

// sectionFileName 用包内条目名（去目录）作临时文件名：one2html 对没有内嵌显示名的节会用文件名兜底节名。
func sectionFileName(entry string) string {
	base := path.Base(strings.ReplaceAll(entry, "\\", "/"))
	ext := strings.ToLower(path.Ext(base))
	if ext != ".one" && ext != ".onepkg" {
		base = stemTitle(base) + ".one"
	}
	// 包内条目名来自外部文件，不能直接当文件名：路径分隔符与 Windows 非法字符一律换成下划线
	base = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '<', '>', '"', '|', '?', '*':
			return '_'
		}
		if r < 0x20 || r == 0x7f {
			return '_'
		}
		return r
	}, base)
	base = strings.TrimRight(base, " .")
	if base == "" || base == "." || strings.HasPrefix(base, ".") {
		base = "section.one"
	}
	return base
}

// convertOneFile 调用 one2html 把磁盘上的一个 .one / .onepkg 转成待导入条目。
// source 是展示给用户的来源路径；inputPath 是原件（inputs 里的文件或临时解包出的 .one）。
func (s *parseSession) convertOneFile(source, inputPath string, size int64) {
	base := path.Base(filepath.ToSlash(inputPath))
	fail := func(msg string) {
		s.addItem(ParsedItem{
			Source: source, Format: FormatOne, Title: stemTitle(base), Size: size,
			Status: "error", Error: msg,
		}, "")
	}

	// 每次转换一个独立的输出目录，解析完立刻删除，不累积临时文件
	outDir, err := os.MkdirTemp("", "zfook-one-*")
	if err != nil {
		fail("创建临时目录失败：" + err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(outDir) }()

	ctx, cancel := context.WithTimeout(s.ctx, one2htmlTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.bridge, "-i", inputPath, "-o", outDir, "--note-tag-icons", "emoji")
	// indicatif 进度条会往 stderr 写控制字符，这里只要错误摘要
	outBytes, runErr := cmd.CombinedOutput()
	if runErr != nil {
		if s.ctx.Err() != nil {
			// 被取消（不是解析失败）：不产生条目，由上层收尾
			return
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			fail("OneNote 解析超时，文件可能过大")
			return
		}
		if msg := summarizeOneErr(string(outBytes)); msg != "" {
			fail("OneNote 解析失败：" + msg)
			return
		}
		fail("OneNote 解析失败：" + runErr.Error())
		return
	}

	var pages []onePageFile
	_ = filepath.WalkDir(outDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(p), ".html") {
			rel, rerr := filepath.Rel(outDir, p)
			if rerr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			pages = append(pages, onePageFile{abs: p, rel: rel, key: strings.ToLower(rel)})
		}
		return nil
	})
	// 遍历顺序不稳定：先按路径排序作兜底，再按 one2html 目录页（<nav>）里的链接顺序重排，
	// 还原 OneNote 里的分区 / 页面顺序（目录页本身不导入，只当顺序索引）。
	sort.Slice(pages, func(i, j int) bool { return pages[i].rel < pages[j].rel })
	rank, tocs := oneOutputOrder(pages)
	sort.SliceStable(pages, func(i, j int) bool { return rank[pages[i].key] < rank[pages[j].key] })

	// 附件 key 带本次输出目录名前缀（页面 HTML 里的图片 src 相对输出根目录）
	runKey := path.Base(filepath.ToSlash(outDir))
	lookup := func(key string) (string, bool) {
		if !strings.HasPrefix(key, runKey+"/") {
			return "", false
		}
		relKey := strings.TrimPrefix(key, runKey+"/")
		if relKey == "" || strings.Contains(relKey, "..") {
			return "", false
		}
		full := filepath.Join(outDir, filepath.FromSlash(relKey))
		st, err := os.Stat(full)
		if err != nil || st.IsDir() || st.Size() == 0 || st.Size() > maxAssetBytes {
			return "", false
		}
		raw, err := os.ReadFile(full)
		if err != nil || !isSupportedImage(raw) {
			return "", false
		}
		assetKey, err := s.storeAsset("one:"+filepath.Clean(full), raw, relKey)
		if err != nil {
			return "", false
		}
		return assetKey, true
	}

	before := len(s.items)
	for _, pf := range pages {
		if s.ctx.Err() != nil {
			return
		}
		if tocs[pf.key] {
			continue // TOC 页（节 / 笔记本目录页）只当顺序索引，不导入
		}
		relHTML := pf.rel
		raw, err := os.ReadFile(pf.abs)
		if err != nil {
			continue
		}
		doc, err := html.Parse(strings.NewReader(string(raw)))
		if err != nil {
			continue
		}
		// 跳过 TOC 页（节 / 笔记本目录页都带 <nav>）；页面本身没有 <nav>。
		// 不再依赖 X-Original-Page-Id 非空——部分文件该 id 可能为空，会把整页漏掉。
		if findHTMLNode(doc, "nav") != nil {
			continue
		}
		relDir := path.Dir(relHTML)
		if relDir == "." {
			relDir = ""
		}
		pageDir := runKey
		if relDir != "" {
			pageDir = runKey + "/" + relDir
		}
		title := pageTitle(doc)
		if title == "" {
			title = stemTitle(relHTML)
		}
		md, keys := convertHTMLPage(doc, pageDir, lookup)
		item := ParsedItem{
			Source:  source,
			Format:  FormatOne,
			Title:   title,
			Dir:     relDir,
			Chars:   charCount(md),
			Images:  len(keys),
			Size:    int64(len(raw)),
			Created: unixMeta(pageMeta(doc, "X-Created-Time")),
			Updated: unixMeta(pageMeta(doc, "X-Updated-Time")),
		}
		if strings.TrimSpace(md) == "" {
			item.Status = "error"
			item.Error = "页面内容为空"
		} else {
			item.Status = "ok"
		}
		s.addItem(item, md)
	}
	if len(s.items) == before {
		fail("没有解析出任何页面")
	}
}

func pageMeta(doc *html.Node, name string) string {
	var found string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != "" || n == nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "meta" && strings.EqualFold(attrVal(n, "name"), name) {
			found = strings.TrimSpace(attrVal(n, "content"))
			return
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return found
}

func pageTitle(doc *html.Node) string {
	t := findHTMLNode(doc, "title")
	if t == nil {
		return ""
	}
	s := strings.TrimSpace(textContent(t))
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.Join(strings.Fields(s), " ")
	if s == "Untitled Page" || s == "" {
		return ""
	}
	return s
}

func unixMeta(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	sec, err := strconv.ParseInt(v, 10, 64)
	if err != nil || sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

func charCount(md string) int {
	// 与 store.Words 一致的粗口径：去掉空白后的字符数
	n := 0
	for _, r := range md {
		if r != ' ' && r != '\n' && r != '\t' && r != '\r' {
			n++
		}
	}
	return n
}

var reANSI = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// summarizeOneErr 从 one2html 的输出里提炼一行能看懂的错误原因。
// color-eyre 的格式是「0: 错误正文 / Location: ... / Backtrace omitted...」，
// 之前只取最后几行，结果把真正的错误原因截掉了。
func summarizeOneErr(s string) string {
	s = reANSI.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r", "")
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.Map(func(r rune) rune {
			if r < 0x20 && r != '\t' {
				return -1
			}
			return r
		}, l)
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		// 跳过日志前缀（[INFO]/[WARN]）与 color-eyre 的噪音行
		if strings.Contains(l, "[INFO]") || strings.Contains(l, "[WARN]") {
			// 保留真正带 "Error" 字样的告警
			if !strings.Contains(strings.ToLower(l), "error") {
				continue
			}
		}
		if strings.HasPrefix(l, "Location:") || strings.Contains(l, "Backtrace omitted") ||
			strings.Contains(l, "Run with `RUST_BACKTRACE") || strings.Contains(l, "Backtrace:") ||
			strings.Contains(l, "RUST_BACKTRACE=1") {
			continue
		}
		lines = append(lines, l)
	}
	if len(lines) == 0 {
		return ""
	}
	// 优先取第一条真正的错误正文（形如 "0: Malformed ..."）
	for _, l := range lines {
		if strings.HasPrefix(l, "0:") {
			l = strings.TrimSpace(strings.TrimPrefix(l, "0:"))
			if i := strings.Index(l, " (in "); i > 0 {
				l = l[:i]
			}
			return truncateRunes(l, 220)
		}
	}
	for _, l := range lines {
		low := strings.ToLower(l)
		if strings.Contains(low, "malformed") || strings.Contains(low, "invalid") || strings.Contains(low, "unsupported") ||
			strings.Contains(low, "not contain") || strings.Contains(low, "failed") || strings.Contains(low, "error") {
			if i := strings.Index(l, " (in "); i > 0 {
				l = l[:i]
			}
			return truncateRunes(l, 220)
		}
	}
	if i := strings.Index(lines[0], " (in "); i > 0 {
		lines[0] = lines[0][:i]
	}
	return truncateRunes(lines[0], 220)
}

func truncateRunes(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n]) + "…"
}
