package importer

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/abemedia/go-cabinet"

	"github.com/tt22yui/zfook/store"
)

func TestCleanRelPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"a.md", "a.md", true},
		{"周报/2026-W51.md", "周报/2026-W51.md", true},
		{"./a/./b.md", "a/b.md", true},
		{"a\\b.md", "a/b.md", true},
		{".obsidian/app.json", "", false},
		{"a/.git/config", "", false},
		{"../evil.md", "", false},
		{"__MACOSX/a.md", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := CleanRelPath(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("CleanRelPath(%q) = (%q,%v), want (%q,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestAnalyzeMarkdownWithImage(t *testing.T) {
	png := mustPNG(t)
	md := "---\ntitle: 读书笔记\ntags: [阅读, 摘要]\n---\n# 第一章\n\n看图：\n\n![图一](./img/a.png)\n\n外链 ![](https://example.com/x.png)\n"
	res := Analyze([]InputFile{
		{Path: "读书/读书笔记.md", Data: []byte(md)},
		{Path: "读书/img/a.png", Data: png},
		{Path: "读书/.obsidian/app.json", Data: []byte("{}")},
	}, "")
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(res.Items))
	}
	it := res.Items[0]
	if it.Status != "ok" || it.Title != "读书笔记" || it.Dir != "读书" {
		t.Fatalf("item = %+v", it)
	}
	if it.Images != 1 || len(it.assets) != 1 || it.assets[0] != "读书/img/a.png" {
		t.Fatalf("assets = %v images=%d", it.assets, it.Images)
	}
	if len(it.Tags) != 2 || res.Ignored != 1 {
		t.Fatalf("tags=%v ignored=%d", it.Tags, res.Ignored)
	}
	if !strings.Contains(it.Content, "![图一](zfook-asset://") {
		t.Fatalf("placeholder missing: %s", it.Content)
	}
	if !strings.Contains(it.Content, "https://example.com/x.png") {
		t.Fatalf("external link should be kept: %s", it.Content)
	}
	if _, ok := res.Assets["读书/img/a.png"]; !ok {
		t.Fatalf("asset not kept: %v", res.Assets)
	}
}

func TestAnalyzeTXTBatchNoMerge(t *testing.T) {
	gbk, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("灵感碎片\n\n第一段第一行\n第一段第二行\n\n第二段"))
	if err != nil {
		t.Fatal(err)
	}
	res := Analyze([]InputFile{
		{Path: "a/灵感碎片.txt", Data: gbk},
		{Path: "a/英文.txt", Data: []byte("Hello\n\nWorld")},
	}, "")
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want 2（每文件一篇，不合并）", len(res.Items))
	}
	it := res.Items[0] // a/灵感碎片.txt 排在前面
	if it.Format != FormatTXT || it.Title != "灵感碎片" || it.Dir != "a" {
		t.Fatalf("item = %+v", it)
	}
	if it.Note != "GB18030" {
		t.Fatalf("encoding = %q", it.Note)
	}
	want := "灵感碎片\n\n第一段第一行  \n第一段第二行\n\n第二段"
	if it.Content != want {
		t.Fatalf("content = %q, want %q", it.Content, want)
	}
	if res.Items[1].Title != "Hello" || res.Items[1].Content != "Hello\n\nWorld" {
		t.Fatalf("item2 = %+v", res.Items[1])
	}
}

func TestHTMLToMarkdown(t *testing.T) {
	page := `<!DOCTYPE html><html><head><title>项目周会</title>
<meta name="X-Original-Page-Id" content="p1"/><meta name="X-Created-Time" content="1700000000"/>
<meta name="X-Updated-Time" content="1700000100"/></head><body>
<div class="title"><div class="container-outline"><div class="outline-element"><span>项目周会</span></div></div></div>
<div class="container-outline"><div class="outline-element"><h2>Todo</h2></div>
<ul class="tagged-list"><li class="outline-element"><span><span aria-checked="true" class="note-tag-icon icon-0 -checkbox -large" role="checkbox"><span class="text">☑</span></span>已完成 <strong style="font-weight: bold;">重点</strong></span></li>
<li class="outline-element"><span><span aria-checked="false" class="note-tag-icon icon-1 -checkbox" role="checkbox"><span class="text">☐</span></span>未完成</span><ul class="tagged-list"><li class="outline-element"><span><span aria-checked="false" class="note-tag-icon icon-2 -checkbox" role="checkbox"><span class="text">☐</span></span>子项</span></li></ul></li></ul>
<div class="outline-element"><p><span style="font-style: italic;">斜体</span> 与 <a href="https://example.com/a b">链接</a></p></div>
<div class="outline-element"><ol class="list-0"><li class="outline-element"><span>第一</span></li><li class="outline-element"><span>第二</span></li></ol></div>
<div class="outline-element"><img alt="示意图" src="pic.png" /></div>
<div class="outline-element"><table><tr><td><div class="outline-element"><p>列A</p></div></td><td><p>列B|竖线</p></td></tr><tr><td><p>1</p></td><td><p>2</p></td></tr></table></div>
<div class="outline-element"><p> </p></div>
</div></body></html>`
	doc := mustParse(t, page)
	md, keys := convertHTMLPage(doc, "笔记本/节", func(k string) bool { return k == "笔记本/节/pic.png" })
	wants := []string{
		"## Todo",
		"- [x] 已完成 **重点**",
		"- [ ] 未完成",
		"  - [ ] 子项",
		"*斜体* 与 [链接](https://example.com/a%20b)",
		"1. 第一",
		"2. 第二",
		"![示意图](zfook-asset://",
		"| 列A | 列B\\|竖线 |",
		"| --- | --- |",
		"| 1 | 2 |",
	}
	for _, w := range wants {
		if !strings.Contains(md, w) {
			t.Errorf("md missing %q\n---\n%s", w, md)
		}
	}
	if strings.Contains(md, "项目周会") {
		t.Errorf("title block should be dropped:\n%s", md)
	}
	if len(keys) != 1 || keys[0] != "笔记本/节/pic.png" {
		t.Errorf("keys = %v", keys)
	}
}

func TestCommitConflictRenameSkipAndKeepTimes(t *testing.T) {
	st := openStore(t)
	// 预置一篇同名笔记（在「inbox/周报」下）
	if _, err := st.CreateDir("inbox/周报"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateNote("inbox/周报", "已存在", nil, "周会"); err != nil {
		t.Fatal(err)
	}
	png := mustPNG(t)
	created := time.Date(2024, 5, 1, 10, 0, 0, 0, time.Local)
	updated := time.Date(2024, 5, 2, 11, 0, 0, 0, time.Local)
	res := Analyze([]InputFile{
		{Path: "周报/周会.md", Data: []byte("---\ntitle: 周会\ncreated: 2024-05-01T10:00:00+08:00\nupdated: 2024-05-02T11:00:00+08:00\n---\n新版周会\n\n![x](a.png)\n")},
		{Path: "周报/a.png", Data: png},
		{Path: "周报/第二篇.md", Data: []byte("# 第二篇\n\n正文")},
	}, "")
	items, sum, err := Commit(st, res, CommitOptions{TargetDir: "inbox", Conflict: "rename", KeepDirs: true, KeepMtime: true})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Imported != 2 || sum.Failed != 0 {
		t.Fatalf("summary = %+v results=%+v", sum, items)
	}
	// 第一轮：周会 → 周会 (2)
	n0, err := st.ReadNote(items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if n0.Title != "周会 (2)" || n0.Dir != "inbox/周报" {
		t.Fatalf("note0 title=%q dir=%q", n0.Title, n0.Dir)
	}
	if !strings.Contains(n0.Content, "/attachments/") || items[0].Images != 1 {
		t.Fatalf("asset not resolved: %s images=%d", n0.Content, items[0].Images)
	}
	if !n0.Created.Equal(created) {
		t.Fatalf("created = %v want %v", n0.Created, created)
	}
	if !n0.Updated.Equal(updated) {
		t.Fatalf("updated = %v want %v", n0.Updated, updated)
	}

	// 再导入到 inbox/周报：skip 模式跳过已存在标题
	res2 := Analyze([]InputFile{{Path: "周报/周会.md", Data: []byte("---\ntitle: 周会\n---\n重复")}}, "")
	items2, sum2, err := Commit(st, res2, CommitOptions{TargetDir: "inbox", Conflict: "skip", KeepDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = items2
	if sum2.Skipped != 1 {
		t.Fatalf("skip failed: %+v %+v", items2, sum2)
	}
	// 已有 周会 / 周会 (2) → 下一个是 周会 (3)
	res3 := Analyze([]InputFile{{Path: "周会2.md", Data: []byte("---\ntitle: 周会\n---\n第三")}}, "")
	items3, _, err := Commit(st, res3, CommitOptions{TargetDir: "inbox", Conflict: "rename"})
	if err != nil {
		t.Fatal(err)
	}
	if items3[0].Title != "周会" {
		// 根目录 inbox 没有「周会」，所以这里不冲突
		t.Fatalf("root title = %q, want 周会", items3[0].Title)
	}
	// 不保留目录结构 → 落在 inbox 根目录；再导一篇同名到 inbox/周报 走 rename → 周会 (3)
	res4 := Analyze([]InputFile{{Path: "周报/周会.md", Data: []byte("---\ntitle: 周会\n---\n第四")}}, "")
	items4, _, err := Commit(st, res4, CommitOptions{TargetDir: "inbox", Conflict: "rename", KeepDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	if items4[0].Title != "周会 (3)" || items4[0].Dir != "inbox/周报" {
		t.Fatalf("title=%q dir=%q, want 周会 (3) in inbox/周报", items4[0].Title, items4[0].Dir)
	}
}

// TestOneNoteSample 用真实的 .one 样本验证 one2html 链路（样本不入库，通过环境变量指定）。
//
//	ZFOOK_TEST_ONE=<sample.one> ZFOOK_ONE2HTML=<one2html 路径> go test ./importer -run OneNote -v
func TestOneNoteSample(t *testing.T) {
	sample := os.Getenv("ZFOOK_TEST_ONE")
	if sample == "" {
		t.Skip("set ZFOOK_TEST_ONE to a .one/.onepkg sample")
	}
	data, err := os.ReadFile(sample)
	if err != nil {
		t.Fatal(err)
	}
	bridge := FindBridge()
	if bridge == "" {
		t.Skip("one2html not found")
	}
	res := Analyze([]InputFile{{Path: filepath.Base(sample), Data: data}}, bridge)
	defer res.Cleanup()
	okN, errN := 0, 0
	for _, it := range res.Items {
		if it.Status == "ok" {
			okN++
		} else {
			errN++
		}
		t.Logf("item: title=%q dir=%q images=%d chars=%d status=%s err=%s\n%s", it.Title, it.Dir, it.Images, it.Chars, it.Status, it.Error, truncate(it.Content, 500))
	}
	if okN == 0 {
		t.Fatalf("no ok items (errors=%d): %+v", errN, res.Items)
	}
	st := openStore(t)
	items, sum, err := Commit(st, res, CommitOptions{TargetDir: "inbox", Conflict: "rename", KeepDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Imported != okN {
		t.Fatalf("imported=%d want %d (%+v)", sum.Imported, okN, items)
	}
	for _, it := range items {
		if it.Status != "created" {
			continue
		}
		n, err := st.ReadNote(it.ID)
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(n.Content) == "" {
			t.Fatalf("empty content for %s", n.Title)
		}
		if strings.Contains(n.Content, assetScheme) {
			t.Fatalf("unresolved asset placeholder in %s", n.Title)
		}
		t.Logf("created note: id=%s dir=%s title=%q\n%s", n.ID, n.Dir, n.Title, truncate(n.Content, 300))
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func mustPNG(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/1x1.png")
	if err != nil {
		t.Fatalf("missing testdata/1x1.png: %v", err)
	}
	return b
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestExtractPackage(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "test-*.cab")
	if err != nil {
		t.Fatal(err)
	}
	w := cabinet.NewWriter(f)
	for name, content := range map[string]string{
		"ATECH.one":     "ONE-DATA",
		"sub\\note.txt": "SUB-DATA",
	} {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	entries, err := extractPackage(raw)
	if err != nil {
		t.Fatalf("extractPackage: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	got := map[string]string{}
	for _, e := range entries {
		got[e.name] = string(e.data)
	}
	if got["ATECH.one"] != "ONE-DATA" || got["sub/note.txt"] != "SUB-DATA" {
		t.Fatalf("entries = %#v", got)
	}
	if _, err := extractPackage([]byte("not a cab")); err == nil {
		t.Fatal("expected error for non-cab data")
	}
}

func TestSummarizeOneErr(t *testing.T) {
	esc := string(rune(27))
	raw := esc + "[35m/path/one2html-2.0.1/src/lib.rs" + esc + "[0m:" + esc + "[35m103" + esc + "[0m\n\n" +
		"   0: Malformed OneNote package: package does not contain a .onetoc2 file\n\n" +
		"Location:/n   /path/root.rs:38\n\n" +
		"Backtrace omitted. Run with RUST_BACKTRACE=1 environment variable to display it.\n"
	got := summarizeOneErr(raw)
	if got != "Malformed OneNote package: package does not contain a .onetoc2 file" {
		t.Fatalf("summarizeOneErr = %q", got)
	}
	if got := summarizeOneErr(esc + "[31mboom" + esc + "[0m"); strings.Contains(got, "31m") {
		t.Fatalf("ansi not stripped: %q", got)
	}
}
