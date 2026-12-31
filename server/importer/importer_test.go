package importer

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/abemedia/go-cabinet"

	"github.com/tt22yui/zfook/store"
)

// writeInputs 把一组输入文件按相对路径写进一个临时 inputs 目录。
func writeInputs(t *testing.T, files map[string][]byte) string {
	t.Helper()
	inputs := t.TempDir()
	for rel, data := range files {
		p := filepath.Join(inputs, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return inputs
}

// parseFiles 跑一遍 Parse，返回解析产物目录与条目。
func parseFiles(t *testing.T, files map[string][]byte, bridge string) (string, []ParsedItem) {
	t.Helper()
	inputs := writeInputs(t, files)
	parsed := filepath.Join(t.TempDir(), "parsed")
	items, err := Parse(ParseOptions{InputsDir: inputs, ParsedDir: parsed, Bridge: bridge})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return parsed, items
}

// readNote 读回解析阶段的正文文件。
func readNote(t *testing.T, parsedDir string, it ParsedItem) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(parsedDir, filepath.FromSlash(it.NoteFile)))
	if err != nil {
		t.Fatalf("read note file %s: %v", it.NoteFile, err)
	}
	return string(b)
}

// commitAll 跑一遍 Commit 并收集全部结果行。
func commitAll(t *testing.T, st *store.Store, parsedDir string, items []ParsedItem, opt CommitOptions) ([]CommitResult, error) {
	t.Helper()
	var out []CommitResult
	err := Commit(st, parsedDir, items, opt, CommitHooks{
		OnResults: func(rows []CommitResult) { out = append(out, rows...) },
	})
	return out, err
}

func resultByTitle(results []CommitResult, title string) *CommitResult {
	for i := range results {
		if results[i].Title == title {
			return &results[i]
		}
	}
	return nil
}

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
		// Windows 盘符 / 冒号（NTFS 备用数据流）/ 其它非法文件名字符：一律忽略，别落盘成怪路径或 500
		{"C:/Users/x/note.md", "", false},
		{"C:////Users////x////note.md", "", false},
		{"weird:name.md", "", false},
		{"a/b:c.md", "", false},
		{"bad<name>.md", "", false},
		{"bad>name.md", "", false},
		{"bad|name.md", "", false},
		{"bad?name.md", "", false},
		{"bad*name.md", "", false},
		{"quote\"name.md", "", false},
		{"a\tb.md", "", false},
		// Windows 会悄悄抹掉段尾空格 / 点，落盘名会与记录不一致
		{"dir /a.md", "", false},
		{"dir./a.md", "", false},
	}
	for _, c := range cases {
		got, ok := CleanRelPath(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("CleanRelPath(%q) = (%q,%v), want (%q,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestParseMarkdownWithImage(t *testing.T) {
	png := mustPNG(t)
	md := "---\ntitle: 读书笔记\ntags: [阅读, 摘要]\n---\n# 第一章\n\n看图：\n\n![图一](./img/a.png)\n\n外链 ![](https://example.com/x.png)\n"
	parsedDir, items := parseFiles(t, map[string][]byte{
		"读书/读书笔记.md":            []byte(md),
		"读书/img/a.png":          png,
		"读书/.obsidian/app.json": []byte("{}"),
	}, "")
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	it := items[0]
	if it.Status != "ok" || it.Title != "读书笔记" || it.Dir != "读书" {
		t.Fatalf("item = %+v", it)
	}
	if it.Images != 1 || it.Index != 0 || it.NoteFile != "notes/0.md" {
		t.Fatalf("images=%d index=%d noteFile=%q", it.Images, it.Index, it.NoteFile)
	}
	if len(it.Tags) != 2 {
		t.Fatalf("tags=%v", it.Tags)
	}
	content := readNote(t, parsedDir, it)
	if !strings.Contains(content, "![图一](zfook-asset://a1.png)") {
		t.Fatalf("placeholder missing: %s", content)
	}
	if !strings.Contains(content, "https://example.com/x.png") {
		t.Fatalf("external link should be kept: %s", content)
	}
	asset, err := os.ReadFile(filepath.Join(parsedDir, "assets", "a1.png"))
	if err != nil || len(asset) != len(png) {
		t.Fatalf("asset not written: %v (%d bytes)", err, len(asset))
	}
}

func TestParseTXTBatchNoMerge(t *testing.T) {
	gbk, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("灵感碎片\n\n第一段第一行\n第一段第二行\n\n第二段"))
	if err != nil {
		t.Fatal(err)
	}
	parsedDir, items := parseFiles(t, map[string][]byte{
		"a/灵感碎片.txt": gbk,
		"a/英文.txt":   []byte("Hello\n\nWorld"),
	}, "")
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2（每文件一篇，不合并）", len(items))
	}
	it := items[0] // a/灵感碎片.txt 排在前面
	if it.Format != FormatTXT || it.Title != "灵感碎片" || it.Dir != "a" {
		t.Fatalf("item = %+v", it)
	}
	if it.Note != "GB18030" {
		t.Fatalf("encoding = %q", it.Note)
	}
	want := "灵感碎片\n\n第一段第一行  \n第一段第二行\n\n第二段"
	if got := readNote(t, parsedDir, it); got != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
	if items[1].Title != "Hello" || readNote(t, parsedDir, items[1]) != "Hello\n\nWorld" {
		t.Fatalf("item2 = %+v", items[1])
	}
}

func TestParseIndexPersisted(t *testing.T) {
	parsedDir, items := parseFiles(t, map[string][]byte{
		"a.md":  []byte("# 甲\n\n正文"),
		"b.txt": []byte("乙\n\n正文"),
	}, "")
	// items.json 必须能读回来，且与返回的条目一致（服务重启后续跑落盘阶段要用）
	got, err := ReadItems(parsedDir)
	if err != nil {
		t.Fatalf("read items.json: %v", err)
	}
	if len(got) != len(items) || len(got) != 2 {
		t.Fatalf("items.json = %+v", got)
	}
	for i := range got {
		if got[i].Index != i || got[i].Title != items[i].Title || got[i].NoteFile != items[i].NoteFile {
			t.Fatalf("item[%d] = %+v, want %+v", i, got[i], items[i])
		}
	}
}

func TestParseCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	inputs := writeInputs(t, map[string][]byte{"a.md": []byte("正文")})
	items, err := Parse(ParseOptions{
		InputsDir: inputs, ParsedDir: filepath.Join(t.TempDir(), "parsed"), Ctx: ctx,
	})
	if err == nil {
		t.Fatal("expected cancel error")
	}
	if len(items) != 0 {
		t.Fatalf("items = %+v, want none", items)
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
	md, keys := convertHTMLPage(doc, "笔记本/节", func(k string) (string, bool) {
		if k == "笔记本/节/pic.png" {
			return "a7.png", true
		}
		return "", false
	})
	wants := []string{
		"## Todo",
		"- [x] 已完成 **重点**",
		"- [ ] 未完成",
		"  - [ ] 子项",
		"*斜体* 与 [链接](https://example.com/a%20b)",
		"1. 第一",
		"2. 第二",
		"![示意图](zfook-asset://a7.png)",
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
	if len(keys) != 1 || keys[0] != "a7.png" {
		t.Errorf("keys = %v", keys)
	}
}

// TestOneNoteTaskListAndTableCellLayout 覆盖 one2html 2.0.1 更贴近真实输出的结构：
// 复选框标签包在带 style 的 span 里、ul.tagged-list 嵌套、div 上的待办标签，
// 以及表格单元格里多个大纲块 / 缩进 / 换行 / 待办项。
func TestOneNoteTaskListAndTableCellLayout(t *testing.T) {
	page := `<!DOCTYPE html><html><head><title>待办与表格</title></head><body>
<div class="title"><div class="container-outline"><div class="outline-element"><span>待办与表格</span></div></div></div>
<div class="container-outline">
<ul class="tagged-list">
<li class="outline-element" style="margin-left: 0px;"><span style="color: rgb(0, 0, 0);"><span class="note-tag-icon icon-0 -checkbox -normal" role="checkbox" aria-checked="false" aria-disabled="true"><span class="text">☐</span></span>买牛奶</span></li>
<li class="outline-element" style="margin-left: 0px;"><span><span class="note-tag-icon icon-1 -checkbox -normal" role="checkbox" aria-checked="true" aria-disabled="true"><span class="text">☑</span></span>写周报</span><ul class="tagged-list"><li class="outline-element" style="margin-left: 72px;"><span><span class="note-tag-icon icon-2 -checkbox -normal" role="checkbox" aria-checked="false"><span class="text">☐</span></span>子任务</span></li></ul></li>
</ul>
<div class="outline-element" style="margin-left: 0px;"><span class="note-tag-icon icon-3 -checkbox -normal" role="checkbox" aria-checked="false"><span class="text">☐</span></span>直接挂在 div 上的待办</div>
</div>
<div class="outline-element"><table cellspacing="0" cellpadding="0"><tr>
<td><div class="outline-element" style="margin-left: 0px;"><p>第一行</p></div><div class="outline-element" style="margin-left: 72px;"><p>缩进行</p></div></td>
<td><div class="outline-element" style="margin-left: 0px;"><p>行一<br>行二</p></div></td>
<td><ul class="tagged-list"><li class="outline-element" style="margin-left: 0px;"><span class="note-tag-icon icon-4 -checkbox -normal" role="checkbox" aria-checked="true"><span class="text">☑</span></span>完成项</li></ul><div class="outline-element" style="margin-left: 72px;"><p>补充</p></div></td>
</tr></table></div>
</body></html>`
	doc := mustParse(t, page)
	md, _ := convertHTMLPage(doc, "笔记本/节", nil)
	wants := []string{
		"- [ ] 买牛奶",
		"- [x] 写周报",
		"  - [ ] 子任务",
		"- [ ] 直接挂在 div 上的待办",
		"| 第一行<br>&nbsp;&nbsp;&nbsp;&nbsp;缩进行 | 行一<br>行二 | - [x] 完成项<br>&nbsp;&nbsp;&nbsp;&nbsp;补充 |",
	}
	for _, w := range wants {
		if !strings.Contains(md, w) {
			t.Errorf("md missing %q\n---\n%s", w, md)
		}
	}
}

func TestCommitConflictRenameSkipAndKeepTimes(t *testing.T) {
	st := openStore(t)
	// 预置一篇同名笔记（在「inbox/周报」下）
	if _, err := st.CreateDir("root/inbox/周报"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateNote("root/inbox/周报", "已存在", nil, "周会"); err != nil {
		t.Fatal(err)
	}
	png := mustPNG(t)
	created := time.Date(2024, 5, 1, 10, 0, 0, 0, time.Local)
	updated := time.Date(2024, 5, 2, 11, 0, 0, 0, time.Local)
	parsedDir, items := parseFiles(t, map[string][]byte{
		"周报/周会.md":  []byte("---\ntitle: 周会\ncreated: 2024-05-01T10:00:00+08:00\nupdated: 2024-05-02T11:00:00+08:00\n---\n新版周会\n\n![x](a.png)\n"),
		"周报/a.png":  png,
		"周报/第二篇.md": []byte("# 第二篇\n\n正文"),
	}, "")
	results, err := commitAll(t, st, parsedDir, items, CommitOptions{TargetDir: "root/inbox", Conflict: "rename", KeepDirs: true, KeepMtime: true})
	if err != nil {
		t.Fatal(err)
	}
	if sum := SummaryOf(results); sum.Imported != 2 || sum.Failed != 0 {
		t.Fatalf("summary = %+v results=%+v", sum, results)
	}
	// 第一轮：周会 → 周会 (2)
	r := resultByTitle(results, "周会 (2)")
	if r == nil || r.Status != "created" || r.Dir != "root/inbox/周报" || r.Images != 1 {
		t.Fatalf("renamed result = %+v (all=%+v)", r, results)
	}
	n0, err := st.ReadNote(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n0.Title != "周会 (2)" || n0.Dir != "root/inbox/周报" {
		t.Fatalf("note0 title=%q dir=%q", n0.Title, n0.Dir)
	}
	if !strings.Contains(n0.Content, "/attachments/") || strings.Contains(n0.Content, assetScheme) {
		t.Fatalf("asset not resolved: %s", n0.Content)
	}
	if !n0.Created.Equal(created) {
		t.Fatalf("created = %v want %v", n0.Created, created)
	}
	if !n0.Updated.Equal(updated) {
		t.Fatalf("updated = %v want %v", n0.Updated, updated)
	}

	// 再导入到 inbox/周报：skip 模式跳过已存在标题
	parsed2, items2 := parseFiles(t, map[string][]byte{
		"周报/周会.md": []byte("---\ntitle: 周会\n---\n重复"),
	}, "")
	results2, err := commitAll(t, st, parsed2, items2, CommitOptions{TargetDir: "root/inbox", Conflict: "skip", KeepDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	if sum := SummaryOf(results2); sum.Skipped != 1 {
		t.Fatalf("skip failed: %+v %+v", results2, sum)
	}

	// 已有 周会 / 周会 (2) → 下一个是 周会 (3)
	parsed3, items3 := parseFiles(t, map[string][]byte{
		"周报/周会.md": []byte("---\ntitle: 周会\n---\n第四"),
	}, "")
	results3, err := commitAll(t, st, parsed3, items3, CommitOptions{TargetDir: "root/inbox", Conflict: "rename", KeepDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	if r := resultByTitle(results3, "周会 (3)"); r == nil || r.Dir != "root/inbox/周报" {
		t.Fatalf("results3 = %+v, want 周会 (3) in inbox/周报", results3)
	}

	// 不保留目录结构 → 落在 inbox 根目录（根目录没有「周会」，不冲突）
	parsed4, items4 := parseFiles(t, map[string][]byte{
		"周报/周会.md": []byte("---\ntitle: 周会\n---\n第五"),
	}, "")
	results4, err := commitAll(t, st, parsed4, items4, CommitOptions{TargetDir: "root/inbox", Conflict: "rename"})
	if err != nil {
		t.Fatal(err)
	}
	if r := resultByTitle(results4, "周会"); r == nil || r.Dir != "root/inbox" {
		t.Fatalf("results4 = %+v, want 周会 in inbox", results4)
	}
}

func TestCommitResumeSkipsExisting(t *testing.T) {
	st := openStore(t)
	parsedDir, items := parseFiles(t, map[string][]byte{
		"a.md": []byte("# 甲\n\n正文"),
		"b.md": []byte("# 乙\n\n正文"),
	}, "")
	// 先只写第一篇（模拟服务重启前已完成的部分结果）
	var first []CommitResult
	err := Commit(st, parsedDir, items, CommitOptions{TargetDir: "root/inbox", Conflict: "rename"}, CommitHooks{
		BatchSize: 1,
		OnResults: func(rows []CommitResult) {
			if len(first) == 0 {
				first = append(first, rows...)
			}
		},
		Ctx: nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || first[0].Index != 0 {
		t.Fatalf("first batch = %+v", first)
	}
	if len(st.AllNoteMeta()) != 2 {
		t.Fatalf("notes = %d, want 2", len(st.AllNoteMeta()))
	}

	// 续跑：index 0 已有结果，只需补 index 1（这里已全部写完，续跑应不产生新笔记）
	before := len(st.AllNoteMeta())
	var again []CommitResult
	err = Commit(st, parsedDir, items, CommitOptions{TargetDir: "root/inbox", Conflict: "rename"}, CommitHooks{
		Existing:  map[int]bool{0: true, 1: true},
		OnResults: func(rows []CommitResult) { again = append(again, rows...) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("resume produced %+v", again)
	}
	if len(st.AllNoteMeta()) != before {
		t.Fatalf("notes changed on empty resume: %d → %d", before, len(st.AllNoteMeta()))
	}
}

// TestCommitReportsProgressBeforeResults 验证每批先回调进度再回调结果：
// 调用方通常在 OnResults 里落盘，这样同一批的进度与结果才能一次写下去（不会进度落后一批）。
func TestCommitReportsProgressBeforeResults(t *testing.T) {
	st := openStore(t)
	parsedDir, items := parseFiles(t, map[string][]byte{
		"a.md": []byte("# 甲\n\n正文"),
		"b.md": []byte("# 乙\n\n正文"),
		"c.md": []byte("# 丙\n\n正文"),
		"d.md": []byte("# 丁\n\n正文"),
	}, "")
	lastDone := 0
	var doneAtResults []int
	processed := 0
	err := Commit(st, parsedDir, items, CommitOptions{TargetDir: "root/inbox", Conflict: "rename"}, CommitHooks{
		BatchSize:  2,
		OnProgress: func(done, total int, current string) { lastDone = done },
		OnResults: func(rows []CommitResult) {
			doneAtResults = append(doneAtResults, lastDone)
			processed += len(rows)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(doneAtResults) != 2 || doneAtResults[0] != 2 || doneAtResults[1] != 4 {
		t.Fatalf("progress when results reported = %v, want [2 4]", doneAtResults)
	}
	if processed != 4 {
		t.Fatalf("processed = %d, want 4", processed)
	}
}

// TestOneNoteSample 用真实的 .one/.onepkg 样本验证 one2html 链路（样本不入库，通过环境变量指定）。
//
//	ZFOOK_TEST_ONE=<sample.onepkg> ZFOOK_ONE2HTML=<one2html 路径> go test ./importer -run OneNote -v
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
	parsedDir, items := parseFiles(t, map[string][]byte{filepath.Base(sample): data}, bridge)
	okN, errN := 0, 0
	for _, it := range items {
		if it.Status == "ok" {
			okN++
		} else {
			errN++
		}
		t.Logf("item: index=%d title=%q dir=%q images=%d chars=%d status=%s err=%s",
			it.Index, it.Title, it.Dir, it.Images, it.Chars, it.Status, it.Error)
		if it.Status == "ok" {
			if strings.Contains(readNote(t, parsedDir, it), assetScheme) {
				t.Logf("  (has asset placeholder)")
			}
		}
	}
	if okN == 0 {
		t.Fatalf("no ok items (errors=%d): %+v", errN, items)
	}
	st := openStore(t)
	results, err := commitAll(t, st, parsedDir, items, CommitOptions{TargetDir: "root/inbox", Conflict: "rename", KeepDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	if sum := SummaryOf(results); sum.Imported != okN {
		t.Fatalf("imported=%d want %d (%+v)", sum.Imported, okN, results)
	}
	for _, it := range results {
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
		t.Logf("created note: id=%s dir=%s title=%q chars=%d", n.ID, n.Dir, n.Title, len(n.Content))
	}
}

func TestPackageEntries(t *testing.T) {
	dir := t.TempDir()
	build := func(name string, files map[string]string) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		w := cabinet.NewWriter(f)
		for fn, content := range files {
			fw, err := w.Create(fn)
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
		if _, err := io.ReadAll(f); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		return p
	}

	// 单分区包（只有 .one）
	secPkg := build("section.cab", map[string]string{
		"ATECH.one":     "ONE-DATA",
		"sub\\note.txt": "SUB-DATA",
	})
	pkg, err := openPackage(secPkg)
	if err != nil {
		t.Fatalf("openPackage: %v", err)
	}
	if pkg.HasTOC() {
		t.Fatal("HasTOC = true, want false")
	}
	secs := pkg.Sections()
	if len(secs) != 1 || secs[0].name != "ATECH.one" {
		t.Fatalf("sections = %+v", secs)
	}
	dst := filepath.Join(t.TempDir(), "ATECH.one")
	if err := pkg.Extract(secs[0], dst); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "ONE-DATA" {
		t.Fatalf("extracted = %q", got)
	}
	_ = pkg.Close()

	// 整本笔记本包（含 .onetoc2）
	nbPkg := build("notebook.cab", map[string]string{
		"open.onetoc2": "TOC",
		"a.one":        "A",
	})
	pkg2, err := openPackage(nbPkg)
	if err != nil {
		t.Fatalf("openPackage(notebook): %v", err)
	}
	if !pkg2.HasTOC() {
		t.Fatal("HasTOC = false, want true")
	}
	_ = pkg2.Close()

	// 非 CAB 数据
	bad := filepath.Join(t.TempDir(), "bad.onepkg")
	if err := os.WriteFile(bad, []byte("not a cab"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openPackage(bad); err == nil {
		t.Fatal("expected error for non-cab data")
	}
}

// TestOneOutputOrderFromTOC 验证按 one2html 目录页（<nav>）还原 OneNote 顺序：
// 顶层目录页指向节，节目录页指向页面；深度优先展开即原顺序，目录页不导入。
func TestOneOutputOrderFromTOC(t *testing.T) {
	outDir := t.TempDir()
	write := func(rel, html string) {
		p := filepath.Join(outDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(html), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 顶层笔记本目录页：分区顺序是「乙节」在前、「组/甲节」在后
	write("笔记本.html", `<html><body><nav><ul>
<li><a href="%E7%AC%94%E8%AE%B0%E6%9C%AC\%E4%B9%99%E8%8A%82.html">乙节</a></li>
<li><a href="%E7%AC%94%E8%AE%B0%E6%9C%AC\%E7%BB%84\%E7%94%B2%E8%8A%82.html">组/甲节</a></li>
</ul></nav></body></html>`)
	// 乙节目录页：页面顺序是「页二」在前、「页一」在后（字母序会反过来）
	write("笔记本/乙节.html", `<html><body><nav><ul>
<li><a href="%E4%B9%99%E8%8A%82\%E9%A1%B5%E4%BA%8C%2Ehtml">页二</a></li>
<li><a href="%E4%B9%99%E8%8A%82\%E9%A1%B5%E4%B8%80%2Ehtml">页一</a></li>
</ul></nav></body></html>`)
	write("笔记本/乙节/页二.html", `<html><head><title>页二</title></head><body>二</body></html>`)
	write("笔记本/乙节/页一.html", `<html><head><title>页一</title></head><body>一</body></html>`)
	// 分组里的甲节目录页：href 相对该目录页所在目录
	write("笔记本/组/甲节.html", `<html><body><nav><ul>
<li><a href="%E7%94%B2%E8%8A%82/%E9%A1%B5%E7%94%B2.html">页甲</a></li>
</ul></nav></body></html>`)
	write("笔记本/组/甲节/页甲.html", `<html><head><title>页甲</title></head><body>甲</body></html>`)
	// 目录页没覆盖到的页面：兜底排在最后
	write("笔记本/乙节/孤页.html", `<html><head><title>孤页</title></head><body>孤</body></html>`)

	var pages []onePageFile
	err := filepath.WalkDir(outDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".html") {
			return nil
		}
		rel, rerr := filepath.Rel(outDir, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		pages = append(pages, onePageFile{abs: p, rel: rel, key: strings.ToLower(rel)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].rel < pages[j].rel })
	rank, tocs := oneOutputOrder(pages)
	sort.SliceStable(pages, func(i, j int) bool { return rank[pages[i].key] < rank[pages[j].key] })

	for _, toc := range []string{"笔记本.html", "笔记本/乙节.html", "笔记本/组/甲节.html"} {
		if !tocs[strings.ToLower(toc)] {
			t.Errorf("TOC %q not detected", toc)
		}
	}
	// 非目录页按 OneNote 顺序：乙节/页二 → 乙节/页一 → 组/甲节/页甲 → 未覆盖的孤页
	var got []string
	for _, pf := range pages {
		if tocs[pf.key] {
			continue
		}
		got = append(got, pf.rel)
	}
	want := []string{"笔记本/乙节/页二.html", "笔记本/乙节/页一.html", "笔记本/组/甲节/页甲.html", "笔记本/乙节/孤页.html"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

// TestCommitMultiBatchKeepsOrder 验证同一目录跨多批落盘后仍保持解析顺序（不是批序倒置）。
func TestCommitMultiBatchKeepsOrder(t *testing.T) {
	st := openStore(t)
	parsedDir, items := parseFiles(t, map[string][]byte{
		"a.md": []byte("# 一\n\n甲正文"),
		"b.md": []byte("# 二\n\n乙正文"),
		"c.md": []byte("# 三\n\n丙正文"),
		"d.md": []byte("# 四\n\n丁正文"),
		"e.md": []byte("# 五\n\n戊正文"),
	}, "")
	if err := Commit(st, parsedDir, items, CommitOptions{TargetDir: "root/inbox", Conflict: "rename"}, CommitHooks{BatchSize: 2}); err != nil {
		t.Fatal(err)
	}
	var inbox *store.TreeNode
	rootNode := st.BuildTree("", "")
	for _, n := range rootNode.Dirs {
		if n.Path == "root/inbox" {
			inbox = n
			break
		}
	}
	if inbox == nil {
		t.Fatal("inbox not found")
	}
	var titles []string
	for _, n := range inbox.Notes {
		titles = append(titles, n.Title)
	}
	if got := strings.Join(titles, ","); got != "一,二,三,四,五" {
		t.Fatalf("inbox order = %s, want 一,二,三,四,五", got)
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

// 根目录导入：targetDir 为空时，带文件夹结构的按相对路径在 root 下建目录，
// 散文件归入 root/导入。
func TestCommitRootTargetKeepsFolderStructure(t *testing.T) {
	st := openStore(t)
	parsedDir, items := parseFiles(t, map[string][]byte{
		"导入资料/例会/项目周会.md": []byte("# 项目周会\n\n周会正文\n"),
		"导入资料/需求评审.md":    []byte("# 需求评审\n\n评审正文\n"),
		"灵感碎片.txt":        []byte("灵感碎片\n\n散文件正文\n"),
	}, "")

	results, err := commitAll(t, st, parsedDir, items, CommitOptions{TargetDir: "", Conflict: "rename", KeepDirs: true})
	if err != nil {
		t.Fatalf("Commit root: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("results = %+v", results)
	}
	byTitle := map[string]string{}
	for _, r := range results {
		if r.Status != "created" {
			t.Fatalf("result not created: %+v", r)
		}
		byTitle[r.Title] = r.Dir
	}
	if byTitle["项目周会"] != "root/导入资料/例会" || byTitle["需求评审"] != "root/导入资料" {
		t.Fatalf("dirs = %+v, want 导入资料/例会 & 导入资料", byTitle)
	}
	if byTitle["灵感碎片"] != "root/导入" {
		t.Fatalf("loose file dir = %q, want 导入", byTitle["灵感碎片"])
	}
	rootNode := st.BuildTree("", "")
	var top []string
	for _, r := range rootNode.Dirs {
		top = append(top, r.Path)
	}
	if strings.Join(top, ",") != "root/导入资料,root/导入" {
		t.Fatalf("tree root dirs = %v, want root/导入资料,root/导入", top)
	}
	// 根级笔记为空（散文件不直接挂在 root）
	if len(rootNode.Notes) != 0 {
		t.Fatalf("root notes polluted: %+v", rootNode.Notes)
	}
}

// 取消保留目录结构：根目录导入全部平铺进顶层「导入」。
func TestCommitRootTargetFlatGoesToImportDir(t *testing.T) {
	st := openStore(t)
	parsedDir, items := parseFiles(t, map[string][]byte{
		"导入资料/例会/项目周会.md": []byte("# 项目周会\n\n周会正文\n"),
		"灵感碎片.txt":        []byte("灵感碎片\n\n散文件正文\n"),
	}, "")
	results, err := commitAll(t, st, parsedDir, items, CommitOptions{TargetDir: "", Conflict: "rename", KeepDirs: false})
	if err != nil {
		t.Fatalf("Commit root flat: %v", err)
	}
	for _, r := range results {
		if r.Status != "created" || r.Dir != "root/导入" {
			t.Fatalf("flat result = %+v, want dir root/导入", r)
		}
	}
}

// 指定目录导入：相对路径仍建在该目录下，散文件直接进该目录（保持旧行为）。
func TestCommitTargetDirStillNestsRelativePath(t *testing.T) {
	st := openStore(t)
	if _, err := st.CreateDir("root/inbox/工作"); err != nil {
		t.Fatal(err)
	}
	parsedDir, items := parseFiles(t, map[string][]byte{
		"导入资料/例会/项目周会.md": []byte("# 项目周会\n\n周会正文\n"),
		"灵感碎片.txt":        []byte("灵感碎片\n\n散文件正文\n"),
	}, "")
	results, err := commitAll(t, st, parsedDir, items, CommitOptions{TargetDir: "root/inbox/工作", Conflict: "rename", KeepDirs: true})
	if err != nil {
		t.Fatalf("Commit ctx: %v", err)
	}
	byTitle := map[string]string{}
	for _, r := range results {
		byTitle[r.Title] = r.Dir
	}
	if byTitle["项目周会"] != "root/inbox/工作/导入资料/例会" || byTitle["灵感碎片"] != "root/inbox/工作" {
		t.Fatalf("dirs = %+v", byTitle)
	}
}
