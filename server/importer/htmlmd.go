package importer

import (
	"net/url"
	"path"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// mdConverter 把 one2html 输出的单页 HTML 转成 Markdown 子集。
// 页面结构（one2html 固定输出）：
//
//	body
//	  div.title                     页面标题 → 丢弃（笔记标题单独存）
//	  div.container-outline         大纲块
//	    div.outline-element         段落/标题/列表项/图片
//	      p / h1..h6 / span / img / table / ul / ol
type mdConverter struct {
	pageDir string
	lookup  func(key string) (string, bool)
	assets  map[string]bool
	order   []string
}

// convertHTMLPage 转换一页 HTML。pageDir 是页面 HTML 相对输出根目录的目录（用于解析图片 src）。
// lookup 把一个附件 key（相对输出根目录）换成最终资产 key；第二个返回值表示是否可用。
func convertHTMLPage(doc *html.Node, pageDir string, lookup func(key string) (string, bool)) (string, []string) {
	c := &mdConverter{pageDir: pageDir, lookup: lookup, assets: map[string]bool{}}
	body := findHTMLNode(doc, "body")
	if body == nil {
		return "", nil
	}
	blocks := c.blocks(body)
	var out []string
	for _, b := range blocks {
		b = cleanBlock(b)
		if b != "" {
			out = append(out, b)
		}
	}
	return strings.Join(out, "\n\n"), c.order
}

func findHTMLNode(n *html.Node, tag string) *html.Node {
	if n.Type == html.ElementNode && n.Data == tag {
		return n
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if r := findHTMLNode(ch, tag); r != nil {
			return r
		}
	}
	return nil
}

func attrVal(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, cls string) bool {
	for _, f := range strings.Fields(attrVal(n, "class")) {
		if f == cls {
			return true
		}
	}
	return false
}

func classContains(n *html.Node, sub string) bool {
	for _, f := range strings.Fields(attrVal(n, "class")) {
		if strings.Contains(f, sub) {
			return true
		}
	}
	return false
}

func isElem(n *html.Node) bool { return n != nil && n.Type == html.ElementNode }

func hasAnyClass(n *html.Node, classes ...string) bool {
	for _, c := range classes {
		if hasClass(n, c) {
			return true
		}
	}
	return false
}

/* ---------------- 块级 ---------------- */

func (c *mdConverter) blocks(n *html.Node) []string {
	var out []string
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		out = append(out, c.blockNodes(ch)...)
	}
	return out
}

func isBlockTag(tag string) bool {
	switch tag {
	case "div", "p", "ul", "ol", "table", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6", "pre":
		return true
	}
	return false
}

// hasBlockChild 判断元素内部是否包含块级元素（需要递归拆块，而不是当行内段落处理）。
func hasBlockChild(n *html.Node) bool {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if !isElem(ch) {
			continue
		}
		if isBlockTag(ch.Data) {
			return true
		}
		if hasBlockChild(ch) && ch.Data != "span" && ch.Data != "a" {
			return true
		}
	}
	return false
}

func (c *mdConverter) blockNodes(n *html.Node) []string {
	if n.Type == html.TextNode {
		if strings.TrimSpace(strings.ReplaceAll(n.Data, "\u00a0", " ")) == "" {
			return nil
		}
		t := cleanBlock(c.renderInlineText(n))
		if t == "" {
			return nil
		}
		return []string{t}
	}
	if n.Type != html.ElementNode {
		return nil
	}
	switch n.Data {
	case "script", "style", "head", "nav", "iframe", "noscript":
		return nil
	case "div":
		if hasClass(n, "title") {
			return nil // 页面标题块
		}
		if hasClass(n, "container-outline") {
			return c.blocks(n)
		}
		if hasClass(n, "outline-element") {
			if hasBlockChild(n) {
				return c.blocks(n)
			}
			// 纯行内内容：图片块 / 手写块单独识别
			if c.onlyImagesAndSpans(n) {
				return c.standaloneImages(n)
			}
			t := cleanBlock(c.renderInlineChildren(n))
			if t == "" {
				return nil
			}
			return []string{t}
		}
		if hasBlockChild(n) {
			return c.blocks(n)
		}
		t := cleanBlock(c.renderInlineChildren(n))
		if t == "" {
			return nil
		}
		return []string{t}
	case "p":
		t := cleanBlock(c.renderInlineChildren(n))
		if t == "" {
			return nil
		}
		return []string{t}
	case "h1", "h2", "h3", "h4", "h5", "h6":
		lvl := int(n.Data[1] - '0')
		t := cleanBlock(c.renderInlineChildren(n))
		t = strings.ReplaceAll(t, "\n", " ")
		if t == "" {
			return nil
		}
		return []string{strings.Repeat("#", lvl) + " " + t}
	case "ul", "ol":
		s := c.renderList(n, "", n.Data == "ol")
		if s == "" {
			return nil
		}
		return []string{s}
	case "table":
		s := c.renderTable(n)
		if s == "" {
			return nil
		}
		return []string{s}
	case "blockquote":
		t := cleanBlock(c.renderInlineChildren(n))
		if t == "" {
			return nil
		}
		return []string{"> " + strings.ReplaceAll(t, "\n", "\n> ")}
	case "pre":
		t := strings.TrimRight(textContent(n), "\n")
		if strings.TrimSpace(t) == "" {
			return nil
		}
		return []string{"```\n" + t + "\n```"}
	case "img":
		if m := c.imageMarkdown(n); m != "" {
			return []string{m}
		}
		return nil
	case "audio", "video", "embed", "object":
		name := attrVal(n, "src")
		if name == "" {
			name = "嵌入文件"
		} else {
			name = path.Base(name)
		}
		return []string{"[附件：" + name + "（未导入）]"}
	case "svg":
		if c.hasText(n) {
			return nil
		}
		return []string{"[手写/绘图]"}
	case "br", "hr":
		return nil
	default:
		// span / a / 其它行内元素直接出现在大纲块里：当段落
		if hasBlockChild(n) {
			return c.blocks(n)
		}
		if hasClass(n, "note-tag-icon") || strings.TrimSpace(textContent(n)) != "" || findTag(n, "img") != nil || findTag(n, "svg") != nil {
			t := cleanBlock(c.renderInline(n))
			if t == "" {
				return nil
			}
			return []string{t}
		}
		return nil
	}
}

// onlyImagesAndSpans：outline-element 内只有 img / span.note-tag-icon / svg 这类行内碎片时，
// 分别成块（图片单独一行，避免和前后文字粘在一起）。
func (c *mdConverter) onlyImagesAndSpans(n *html.Node) bool {
	hasBlockLike := false
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if !isElem(ch) {
			continue
		}
		if ch.Data == "img" {
			continue
		}
		if ch.Data == "svg" && !c.hasText(ch) {
			continue
		}
		if ch.Data == "span" && (hasClass(ch, "note-tag-icon") || classContains(ch, "ink")) {
			continue
		}
		hasBlockLike = true
		break
	}
	if hasBlockLike {
		return false
	}
	// 至少有一个 img / svg / 非空文本才算
	return findTag(n, "img") != nil || findTag(n, "svg") != nil || strings.TrimSpace(textContent(n)) != ""
}

func (c *mdConverter) standaloneImages(n *html.Node) []string {
	var out []string
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if !isElem(ch) {
			if strings.TrimSpace(strings.ReplaceAll(textContent(ch), "\u00a0", " ")) != "" {
				if t := cleanBlock(c.renderInlineText(ch)); t != "" {
					out = append(out, t)
				}
			}
			continue
		}
		switch {
		case ch.Data == "img":
			if m := c.imageMarkdown(ch); m != "" {
				out = append(out, m)
			}
		case ch.Data == "svg":
			if !c.hasText(ch) {
				out = append(out, "[手写/绘图]")
			}
		case ch.Data == "span" && classContains(ch, "ink") && findTag(ch, "svg") != nil && !c.hasText(ch):
			out = append(out, "[手写/绘图]")
		default:
			if t := cleanBlock(c.renderInline(ch)); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

func (c *mdConverter) hasText(n *html.Node) bool {
	return strings.TrimSpace(strings.ReplaceAll(textContent(n), "\u00a0", " ")) != ""
}

func textContent(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		b.WriteString(textContent(ch))
	}
	return b.String()
}

func findTag(n *html.Node, tag string) *html.Node {
	if n.Type == html.ElementNode && n.Data == tag {
		return n
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if r := findTag(ch, tag); r != nil {
			return r
		}
	}
	return nil
}

/* ---------------- 行内 ---------------- */

// renderInlineChildren 渲染元素内部所有子节点的行内 Markdown。
func (c *mdConverter) renderInlineChildren(n *html.Node) string {
	var b strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		b.WriteString(c.renderInline(ch))
	}
	return b.String()
}

func (c *mdConverter) renderInlineText(n *html.Node) string {
	return escapeMDText(n.Data)
}

// renderInline 渲染单个节点为行内 Markdown。
func (c *mdConverter) renderInline(n *html.Node) string {
	if n.Type == html.TextNode {
		return c.renderInlineText(n)
	}
	if n.Type != html.ElementNode {
		return ""
	}
	switch n.Data {
	case "br":
		return "  \n"
	case "img":
		return c.imageMarkdown(n)
	case "a":
		inner := strings.TrimSpace(c.renderInlineChildren(n))
		href := strings.TrimSpace(attrVal(n, "href"))
		if href == "" {
			return inner
		}
		if inner == "" {
			inner = escapeMDText(href)
		}
		return "[" + inner + "](" + mdURL(href) + ")"
	case "strong", "b":
		return wrapMarker(c.renderInlineChildren(n), "**")
	case "em", "i":
		return wrapMarker(c.renderInlineChildren(n), "*")
	case "s", "del", "strike":
		return wrapMarker(c.renderInlineChildren(n), "~~")
	case "code", "kbd", "samp":
		inner := textContent(n)
		if inner == "" {
			return ""
		}
		return "`" + inner + "`"
	case "span":
		return c.renderSpan(n)
	case "svg":
		if c.hasText(n) {
			return c.renderInlineChildren(n)
		}
		return "[手写/绘图]"
	case "audio", "video", "embed", "object":
		name := attrVal(n, "src")
		if name == "" {
			name = "嵌入文件"
		} else {
			name = path.Base(name)
		}
		return "[附件：" + name + "（未导入）]"
	case "u", "sup", "sub", "cite", "q", "small", "mark", "abbr", "time", "label":
		return c.renderInlineChildren(n)
	case "p", "div", "li", "blockquote":
		// 嵌套在行内上下文里的块：两侧留空格，避免文字粘连
		inner := c.renderInlineChildren(n)
		if strings.TrimSpace(inner) == "" {
			return ""
		}
		return " " + inner + " "
	default:
		return c.renderInlineChildren(n)
	}
}

func (c *mdConverter) renderSpan(n *html.Node) string {
	if hasClass(n, "note-tag-icon") {
		// 复选框等标记：emoji 模式输出 ☑ / ☐ / 其它标记 emoji 文本
		if t := findTag(n, "span"); t != nil && hasClass(t, "text") {
			return textContent(t)
		}
		return strings.TrimSpace(textContent(n))
	}
	if classContains(n, "ink-space") {
		return ""
	}
	inner := c.renderInlineChildren(n)
	if classContains(n, "ink") && strings.TrimSpace(inner) == "" && findTag(n, "svg") != nil {
		return "[手写/绘图]"
	}
	if strings.TrimSpace(inner) == "" {
		return inner
	}
	style := attrVal(n, "style")
	if style == "" {
		return inner
	}
	if cssProp(style, "font-weight") == "bold" || isBoldWeight(cssProp(style, "font-weight")) {
		inner = wrapMarker(inner, "**")
	}
	if cssProp(style, "font-style") == "italic" {
		inner = wrapMarker(inner, "*")
	}
	if strings.Contains(cssProp(style, "text-decoration"), "line-through") {
		inner = wrapMarker(inner, "~~")
	}
	return inner
}

func isBoldWeight(v string) bool {
	switch v {
	case "600", "700", "800", "900", "bolder":
		return true
	}
	return false
}

// cssProp 从 style 属性里取单个声明的值（已去空白、小写）。
func cssProp(style, prop string) string {
	for _, part := range strings.Split(style, ";") {
		k, v, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), prop) {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	return ""
}

// wrapMarker 用成对标记包裹文字，前后空白挪到标记外面，避免 ** 粘连失效。
func wrapMarker(s, marker string) string {
	core := strings.TrimSpace(s)
	if core == "" {
		return s
	}
	lead := s[:strings.Index(s, core)]
	trail := s[strings.Index(s, core)+len(core):]
	// 去掉核心内部首尾换行以外的空白即可
	return lead + marker + core + marker + trail
}

// escapeMDText 转义正文里会被当成 Markdown 语法的字符；连续空白压成单个空格，
// 但保留节点首尾的那个空格（相邻行内节点之间的空格不能丢）。
func escapeMDText(s string) string {
	s = strings.ReplaceAll(s, "\u00a0", " ")
	if s == "" {
		return ""
	}
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		if r == ' ' || r == '\n' || r == '\t' || r == '\r' || r == '\f' || r == '\v' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		prevSpace = false
		switch r {
		case '\\', '*', '_', '`', '[', ']', '~':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func mdURL(u string) string {
	// 空格、括号会切断 Markdown 链接语法，统一转义
	rp := strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29", "<", "%3C", ">", "%3E", "\n", "")
	return rp.Replace(u)
}

func (c *mdConverter) imageMarkdown(n *html.Node) string {
	src := strings.TrimSpace(attrVal(n, "src"))
	if src == "" || strings.HasPrefix(strings.ToLower(src), "data:") {
		return ""
	}
	alt := attrVal(n, "alt")
	key, ok := c.resolveAsset(src)
	if !ok {
		if strings.TrimSpace(alt) != "" {
			return escapeMDText(strings.TrimSpace(alt))
		}
		return ""
	}
	if !c.assets[key] {
		c.assets[key] = true
		c.order = append(c.order, key)
	}
	altEsc := strings.NewReplacer("[", "\\[", "]", "\\]", "\n", " ").Replace(alt)
	return "![" + altEsc + "](" + assetPlaceholder(key) + ")"
}

func (c *mdConverter) resolveAsset(src string) (string, bool) {
	src = strings.SplitN(src, "#", 2)[0]
	src = strings.SplitN(src, "?", 2)[0]
	if src == "" {
		return "", false
	}
	cands := []string{src}
	if dec, err := url.PathUnescape(src); err == nil && dec != src {
		cands = append(cands, dec)
	}
	for _, s := range cands {
		s = strings.ReplaceAll(s, "\\", "/")
		if strings.HasPrefix(strings.ToLower(s), "http://") || strings.HasPrefix(strings.ToLower(s), "https://") {
			continue
		}
		s = strings.TrimPrefix(s, "/")
		key := path.Clean(path.Join(c.pageDir, s))
		if strings.HasPrefix(key, "../") || key == ".." {
			continue
		}
		if c.lookup == nil {
			continue
		}
		// lookup 顺带把图片落成资产文件，返回最终资产 key（aN.ext）
		if assetKey, ok := c.lookup(key); ok && assetKey != "" {
			return assetKey, true
		}
	}
	return "", false
}

/* ---------------- 列表 ---------------- */

func (c *mdConverter) renderList(n *html.Node, indent string, ordered bool) string {
	var lines []string
	idx := 0
	for li := n.FirstChild; li != nil; li = li.NextSibling {
		if !isElem(li) || li.Data != "li" {
			continue
		}
		// 找复选框标记（任务列表）
		var cb *html.Node
		hasCb := false
		var walk func(*html.Node) *html.Node
		walk = func(x *html.Node) *html.Node {
			for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
				if !isElem(ch) {
					continue
				}
				if ch.Data == "span" && hasClass(ch, "note-tag-icon") && classContains(ch, "-checkbox") {
					return ch
				}
				if ch.Data == "ul" || ch.Data == "ol" {
					continue // 嵌套列表里的标记归子项
				}
				if r := walk(ch); r != nil {
					return r
				}
			}
			return nil
		}
		cb = walk(li)
		hasCb = cb != nil
		checked := hasCb && attrVal(cb, "aria-checked") == "true"

		// 收集 li 的直接内容（排除嵌套列表），并跳过复选框节点所在子树
		var inline strings.Builder
		var nested []*html.Node
		for ch := li.FirstChild; ch != nil; ch = ch.NextSibling {
			if isElem(ch) && (ch.Data == "ul" || ch.Data == "ol") {
				nested = append(nested, ch)
				continue
			}
			inline.WriteString(c.inlineSkip(ch, cb))
		}
		text := strings.TrimSpace(strings.ReplaceAll(inline.String(), "\u00a0", " "))
		text = strings.TrimSpace(text)

		marker := "- "
		if ordered {
			idx++
			marker = itoa(idx) + ". "
		}
		if hasCb {
			if checked {
				marker = "- [x] "
			} else {
				marker = "- [ ] "
			}
		}
		if text != "" || len(nested) == 0 {
			if text != "" {
				lines = append(lines, indent+marker+text)
			} else if hasCb {
				lines = append(lines, indent+marker)
			}
		}
		// 子列表缩进到当前项正文起始列（与标记宽度对齐，有序列表 / 任务列表才不会被解析成同级）
		childIndent := indent + strings.Repeat(" ", len(marker))
		for _, nl := range nested {
			sub := c.renderList(nl, childIndent, nl.Data == "ol")
			if sub != "" {
				lines = append(lines, sub)
			}
		}
	}
	return strings.Join(lines, "\n")
}

// inlineSkip 与 renderInline 相同，但跳过 skip 子树（复选框节点及其内部）。
func (c *mdConverter) inlineSkip(n *html.Node, skip *html.Node) string {
	if skip != nil && n == skip {
		return ""
	}
	if n.Type == html.ElementNode && skip != nil && containsNode(n, skip) && n != skip {
		// 只有包含 skip 才需要逐子节点走
		var b strings.Builder
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			b.WriteString(c.inlineSkip(ch, skip))
		}
		return b.String()
	}
	return c.renderInline(n)
}

func containsNode(root, target *html.Node) bool {
	if root == target {
		return true
	}
	for ch := root.FirstChild; ch != nil; ch = ch.NextSibling {
		if containsNode(ch, target) {
			return true
		}
	}
	return false
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

/* ---------------- 表格 ---------------- */

func (c *mdConverter) renderTable(n *html.Node) string {
	var rows [][]string
	var collectTr func(*html.Node)
	collectTr = func(x *html.Node) {
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			if !isElem(ch) {
				continue
			}
			if ch.Data == "tr" {
				var cells []string
				for td := ch.FirstChild; td != nil; td = td.NextSibling {
					if !isElem(td) || (td.Data != "td" && td.Data != "th") {
						continue
					}
					cell := c.renderInlineChildren(td)
					cell = strings.ReplaceAll(cell, "\u00a0", " ")
					// 多段内容用 <br> 连接
					parts := strings.Split(cell, "  \n")
					for i := range parts {
						parts[i] = strings.TrimSpace(parts[i])
					}
					s := strings.TrimSpace(strings.Join(parts, "<br>"))
					s = strings.Join(strings.Fields(s), " ")
					s = strings.ReplaceAll(s, "|", "\\|")
					cells = append(cells, s)
				}
				if len(cells) > 0 {
					rows = append(rows, cells)
				}
				continue
			}
			if ch.Data == "tbody" || ch.Data == "thead" || ch.Data == "tfoot" {
				collectTr(ch)
			}
		}
	}
	collectTr(n)
	if len(rows) == 0 {
		return ""
	}
	max := 0
	for _, r := range rows {
		if len(r) > max {
			max = len(r)
		}
	}
	if max == 0 {
		return ""
	}
	// 所有单元格都为空则跳过整张表
	any := false
	for _, r := range rows {
		for _, c := range r {
			if c != "" {
				any = true
				break
			}
		}
		if any {
			break
		}
	}
	if !any {
		return ""
	}
	for i := range rows {
		for len(rows[i]) < max {
			rows[i] = append(rows[i], "")
		}
	}
	var b strings.Builder
	writeRow := func(r []string) {
		b.WriteString("|")
		for _, cell := range r {
			b.WriteString(" ")
			b.WriteString(cell)
			b.WriteString(" |")
		}
		b.WriteString("\n")
	}
	writeRow(rows[0])
	b.WriteString("|")
	for i := 0; i < max; i++ {
		b.WriteString(" --- |")
	}
	b.WriteString("\n")
	for _, r := range rows[1:] {
		writeRow(r)
	}
	return strings.TrimRight(b.String(), "\n")
}

/* ---------------- 清理 ---------------- */

var reMultiNewline = regexp.MustCompile(`\n{3,}`)

func cleanBlock(s string) string {
	s = strings.ReplaceAll(s, "\u00a0", " ")
	// 行尾空白清理，但保留 Markdown 硬换行（两个空格 + 换行）
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasSuffix(l, "  ") {
			lines[i] = strings.TrimRight(l, " \t")
			if strings.TrimSpace(lines[i]) != "" {
				lines[i] += "  "
			}
		} else {
			lines[i] = strings.TrimRight(l, " \t")
		}
	}
	s = strings.Join(lines, "\n")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// 纯占位空白
	if strings.TrimSpace(strings.ReplaceAll(s, "\u00a0", " ")) == "" {
		return ""
	}
	return s
}
