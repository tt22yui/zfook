package importer

import (
	"context"
	"errors"
	"net/http"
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

// parseOneFile 把一个 .one / .onepkg 转成待导入条目。
//
// · .one：直接交给 one2html；
// · .onepkg：先用纯 Go 解 CAB —— 含 .onetoc2 的整本笔记本包交给 one2html 按笔记本解析；
//
//	只有 .one 的单分区包（OneNote「导出 → OneNote 包」常见产物）逐节解析。
//
// 解析失败的输入返回 error 条目，不打断同批其它文件。
func parseOneFile(rel string, data []byte, bridge string, res *Result, usedAssets map[string]bool) []Item {
	fail := func(msg string) []Item {
		return []Item{{
			Source: rel, Format: FormatOne, Title: stemTitle(rel), Size: len(data),
			Status: "error", Error: msg,
		}}
	}
	if bridge == "" {
		return fail("OneNote 解析组件不可用（未找到 one2html）")
	}
	if len(data) == 0 {
		return fail("文件为空")
	}
	ext := strings.ToLower(path.Ext(rel))
	if ext != ".onepkg" {
		return convertOneViaBridge(rel, path.Base(rel), data, bridge, res, usedAssets)
	}

	entries, err := extractPackage(data)
	if err != nil {
		return fail("OneNote 解析失败：" + err.Error())
	}
	hasTOC := false
	var sections []pkgEntry
	for _, e := range entries {
		switch strings.ToLower(path.Ext(e.name)) {
		case ".onetoc2":
			hasTOC = true
		case ".one":
			sections = append(sections, e)
		}
	}
	if hasTOC {
		// 整本笔记本包：保持 one2html 原生的 onepkg 解析（目录名取包文件名）
		return convertOneViaBridge(rel, path.Base(rel), data, bridge, res, usedAssets)
	}
	if len(sections) == 0 {
		return fail("OneNote 解析失败：包内没有 .one 或 .onetoc2 文件")
	}
	// 单分区包：逐节解析，任一节失败不影响其它节
	var out []Item
	var firstErr string
	for _, sec := range sections {
		items := convertOneViaBridge(rel, path.Base(sec.name), sec.data, bridge, res, usedAssets)
		for _, it := range items {
			if it.Status == "error" && firstErr == "" {
				firstErr = it.Error
			}
		}
		out = append(out, items...)
	}
	if len(out) == 0 {
		if firstErr != "" {
			return fail(firstErr)
		}
		return fail("没有解析出任何页面")
	}
	return out
}

// convertOneViaBridge 写临时文件 → 调用 one2html → 把每页 HTML 转成一条待导入条目。
// source 是展示给用户的来源路径；inputBase 用作临时文件名（one2html 对没有内嵌显示名的节会用文件名兜底）。
func convertOneViaBridge(source, inputBase string, data []byte, bridge string, res *Result, usedAssets map[string]bool) []Item {
	fail := func(msg string) []Item {
		return []Item{{
			Source: source, Format: FormatOne, Title: stemTitle(inputBase), Size: len(data),
			Status: "error", Error: msg,
		}}
	}
	tmp, err := os.MkdirTemp("", "zfook-one-*")
	if err != nil {
		return fail("创建临时目录失败：" + err.Error())
	}
	res.TempDirs = append(res.TempDirs, tmp)

	base := path.Base(inputBase)
	ext := strings.ToLower(path.Ext(base))
	if ext != ".one" && ext != ".onepkg" {
		base = stemTitle(base) + ".one"
	}
	inPath := filepath.Join(tmp, base)
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		return fail("写入临时文件失败：" + err.Error())
	}
	outDir := filepath.Join(tmp, "out")

	ctx, cancel := context.WithTimeout(context.Background(), one2htmlTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bridge, "-i", inPath, "-o", outDir, "--note-tag-icons", "emoji")
	// indicatif 进度条会往 stderr 写控制字符，这里只要错误摘要
	outBytes, runErr := cmd.CombinedOutput()
	if runErr != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fail("OneNote 解析超时，文件可能过大")
		}
		msg := summarizeOneErr(string(outBytes))
		if msg != "" {
			return fail("OneNote 解析失败：" + msg)
		}
		return fail("OneNote 解析失败：" + runErr.Error())
	}

	var pages []string
	_ = filepath.WalkDir(outDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(p), ".html") {
			pages = append(pages, p)
		}
		return nil
	})
	sort.Strings(pages)

	// 每次转换的附件 key 带唯一前缀（临时目录名），避免多个文件/多个节里同名图片互相覆盖
	runKey := path.Base(filepath.ToSlash(tmp))
	lookup := func(key string) bool {
		if !strings.HasPrefix(key, runKey+"/") {
			return false
		}
		relKey := strings.TrimPrefix(key, runKey+"/")
		full := filepath.Join(outDir, filepath.FromSlash(relKey))
		st, err := os.Stat(full)
		if err != nil || st.IsDir() || st.Size() == 0 || st.Size() > maxAssetBytes {
			return false
		}
		if _, loaded := res.Assets[key]; loaded {
			return true
		}
		raw, err := os.ReadFile(full)
		if err != nil || !isSupportedImage(raw) {
			return false
		}
		res.Assets[key] = raw
		return true
	}

	var items []Item
	for _, p := range pages {
		relHTML, _ := filepath.Rel(outDir, p)
		relHTML = filepath.ToSlash(relHTML)
		raw, err := os.ReadFile(p)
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
		for _, k := range keys {
			usedAssets[k] = true
		}
		item := Item{
			Source:  source,
			Format:  FormatOne,
			Title:   title,
			Dir:     relDir,
			Chars:   charCount(md),
			Images:  len(keys),
			Size:    len(raw),
			Created: unixMeta(pageMeta(doc, "X-Created-Time")),
			Updated: unixMeta(pageMeta(doc, "X-Updated-Time")),
		}
		item.Content = md
		if strings.TrimSpace(md) == "" {
			item.Status = "error"
			item.Error = "页面内容为空"
		} else {
			item.Status = "ok"
		}
		item.assets = keys
		items = append(items, item)
	}
	if len(items) == 0 {
		return fail("没有解析出任何页面")
	}
	return items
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

// isSupportedImage 与 store.SaveUpload 的类型校验保持一致（png / jpeg / gif / webp）。
func isSupportedImage(data []byte) bool {
	switch http.DetectContentType(data) {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}
