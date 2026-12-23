package importer

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const one2htmlTimeout = 180 * time.Second

// parseOneFile 调用 one2html 把一个 .one / .onepkg 转成 HTML，再把每页 HTML 转成一条待导入条目。
// 解析失败的 OneNote 文件返回一条 error 条目，不打断同批其它文件。
func parseOneFile(rel string, data []byte, bridge string, res *Result, usedAssets map[string]bool) []Item {
	fail := func(msg string) []Item {
		return []Item{{
			Source: rel, Format: FormatOne, Title: stemTitle(rel), Dir: "", Size: len(data),
			Status: "error", Error: msg,
		}}
	}
	if bridge == "" {
		return fail("OneNote 解析组件不可用（未找到 one2html）")
	}
	if len(data) == 0 {
		return fail("文件为空")
	}
	tmp, err := os.MkdirTemp("", "zfook-one-*")
	if err != nil {
		return fail("创建临时目录失败：" + err.Error())
	}
	res.TempDirs = append(res.TempDirs, tmp)

	// 用原始文件名写临时文件：one2html 对没有内嵌显示名的节/笔记本会用文件名兜底，
	// 统一写成 input.one 会把目录名也变成 input。
	base := path.Base(rel)
	ext := strings.ToLower(path.Ext(base))
	if ext != ".one" && ext != ".onepkg" {
		base = stemTitle(rel) + ".one"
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

	// lookup：判断某个附件 key 对应的文件是否存在且是可上传的图片
	lookup := func(key string) bool {
		full := filepath.Join(outDir, filepath.FromSlash(key))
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
		// 只处理页面文件：one2html 的 TOC（节/笔记本目录页）没有 X-Original-Page-Id
		if pageMeta(doc, "X-Original-Page-Id") == "" {
			continue
		}
		pageDir := path.Dir(relHTML)
		if pageDir == "." {
			pageDir = ""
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
			Source:  rel,
			Format:  FormatOne,
			Title:   title,
			Dir:     pageDir,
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

func summarizeOneErr(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\x1b' || r == '\r' {
			return -1
		}
		if r < 0x20 && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
	lines := strings.Split(s, "\n")
	var picked []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		// 进度条残片 / INFO 日志跳过
		if strings.Contains(l, "[INFO]") {
			continue
		}
		picked = append(picked, l)
	}
	if len(picked) == 0 {
		return ""
	}
	// 取最后几行，最接近真正报错
	if len(picked) > 3 {
		picked = picked[len(picked)-3:]
	}
	msg := strings.Join(picked, " | ")
	rs := []rune(msg)
	if len(rs) > 240 {
		msg = string(rs[:240]) + "…"
	}
	return msg
}

// isSupportedImage 与 store.SaveUpload 的类型校验保持一致（png / jpeg / gif / webp）。
func isSupportedImage(data []byte) bool {
	switch http.DetectContentType(data) {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}
