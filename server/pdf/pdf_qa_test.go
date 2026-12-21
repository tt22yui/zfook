package pdf

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// qaRenderer 建一个渲染器用于测排版工具函数（字体解压走 sync.Once，开销可控）。
func qaRenderer(t *testing.T) *renderer {
	t.Helper()
	r, err := newRenderer("", Options{})
	if err != nil {
		t.Fatalf("newRenderer: %v", err)
	}
	return r
}

// qaRender 渲染并兜住 panic（渲染器 panic 会让整个测试进程崩掉，看不到其它用例结果）。
func qaRender(md string, opts Options) (out []byte, err error, panicked any) {
	defer func() {
		if p := recover(); p != nil {
			panicked = p
		}
	}()
	out, err = Render(md, opts)
	return out, err, nil
}

// 行宽：一行里所有片段的宽度之和。
func qaLineWidth(r *renderer, ln []lineSpan, base float64) float64 {
	w := 0.0
	for _, s := range ln {
		style, size := r.spanFont(s.flags, base)
		w += r.textWidth(s.text, style, size)
	}
	return w
}

// 折行结果不能超出可用宽度，且不能丢字。
func TestQAWrapTokensNeverOverflows(t *testing.T) {
	r := qaRenderer(t)
	const maxW = 178.0
	inputs := []string{
		strings.Repeat("A", 400),
		strings.Repeat("中", 300),
		strings.Repeat("supercalifragilistic ", 40),
		"混合 MiXeD 中文与English以及`code`和**加粗**",
		"（括号开头不能断行）" + strings.Repeat("内容", 120),
		"行尾标点不应被留在行首：" + strings.Repeat("这是句子，", 60),
	}
	for i, in := range inputs {
		lines := r.wrapTokens(buildTokens([]span{{text: in}}), bodySize, maxW)
		if len(lines) == 0 {
			t.Fatalf("case %d 没有排到任何行", i)
		}
		var joined strings.Builder
		for _, ln := range lines {
			if w := qaLineWidth(r, ln, bodySize); w > maxW+0.05 {
				t.Fatalf("case %d 行宽 %.2f 超过可用宽度 %.2f", i, w, maxW)
			}
			for _, s := range ln {
				joined.WriteString(s.text)
			}
		}
		// 折行只允许丢空格，不能丢可见字符
		got := strings.ReplaceAll(joined.String(), " ", "")
		want := strings.ReplaceAll(in, " ", "")
		if got != want {
			t.Fatalf("case %d 折行丢字：len %d vs %d", i, len([]rune(got)), len([]rune(want)))
		}
	}
}

// 行尾禁则：开括号 / 开引号不能留在行尾（应与后面的字合并成一个词元）。
func TestQABuildTokensNoBreakAfter(t *testing.T) {
	tokens := buildTokens([]span{{text: strings.Repeat("甲", 40) + "（乙）"}})
	for _, tok := range tokens {
		for _, open := range noBreakAfter {
			if strings.HasSuffix(tok.text, string(open)) && tok.text != string(open) {
				// 只有整行都是这个符号时才允许单独成行
				t.Fatalf("词元 %q 以开括号 / 开引号结尾", tok.text)
			}
		}
	}
	// 「，」这类行首禁则标点应并到前一个词元里
	tokens = buildTokens([]span{{text: strings.Repeat("乙", 40) + "，"}})
	if n := len(tokens); n == 0 || !strings.HasSuffix(tokens[n-1].text, "，") || len([]rune(tokens[n-1].text)) < 2 {
		t.Fatalf("行首禁则标点没有与前文合并：%+v", tokens[len(tokens)-1:])
	}
}

// hardSplit：即使单个字符比容器还宽也必须推进（不能返回空切片导致死循环）。
func TestQAHardSplitAlwaysProgresses(t *testing.T) {
	r := qaRenderer(t)
	for _, maxW := range []float64{8, 20, 60} {
		pieces := r.hardSplit(strings.Repeat("字", 50), "", bodySize, maxW)
		if len(pieces) == 0 {
			t.Fatalf("maxW=%.0f 没有返回任何片段", maxW)
		}
		if got := strings.Join(pieces, ""); got != strings.Repeat("字", 50) {
			t.Fatalf("maxW=%.0f 拼接后丢字", maxW)
		}
		// 正常字符宽度远小于 maxW，除最后一段外都不应超宽
		for i, p := range pieces[:len(pieces)-1] {
			if w := r.textWidth(p, "", bodySize); w > maxW+0.05 {
				t.Fatalf("maxW=%.0f 第 %d 段宽 %.2f 超宽", maxW, i, w)
			}
		}
	}
	// 极窄容器 + 超宽单字符：至少返回一段（允许这一段超宽）
	if pieces := r.hardSplit("中", "", bodySize, 0.1); len(pieces) != 1 || pieces[0] != "中" {
		t.Fatalf("超宽单字符应原样返回：%v", pieces)
	}
}

// 各种极端文档都要能出合法 PDF，且页数不失控（不出现空页爆炸 / 溢出边界）。
func TestQARenderEdgeDocuments(t *testing.T) {
	wideTable := func(ncols int) string {
		var head, sep, row strings.Builder
		for i := 0; i < ncols; i++ {
			head.WriteString("| 列")
			head.WriteString(strings.Repeat("甲", (i%3)+1))
			sep.WriteString("| --- ")
			row.WriteString("| 值")
			row.WriteString(strings.Repeat("乙", (i%5)+1))
		}
		head.WriteString("|\n")
		sep.WriteString("|\n")
		row.WriteString("|\n")
		return head.String() + sep.String() + row.String()
	}

	cases := []struct {
		name  string
		md    string
		pages int // 期望页数上限（0 表示不限）
	}{
		{"只有标题", "# 只有标题\n", 1},
		{"只有一个分隔线", "---\n", 1},
		{"只有缺图", "![架构图](/attachments/none.png)\n", 1},
		{"超长无空格英文串", strings.Repeat("supercalifragilisticexpialidocious", 80), 0},
		{"超长无空格 URL", "https://example.com/" + strings.Repeat("very-long-path-segment/", 60), 0},
		{"混合中英文与行内代码", "中文**粗体**和*斜体*混合 `inline code with spaces` 与 English words 再来一次\n", 1},
		{"超级加粗嵌套", "**粗 *斜* 粗** 与 ~~删除线~~ 与 `a**b**c`\n", 1},
		{"多列表格 14 列", wideTable(14), 1},
		{"多列表格 30 列", wideTable(30), 1},
		{"单元格超长", "| 名称 | 说明 |\n| --- | --- |\n| 长 | " + strings.Repeat("很长的说明文字", 200) + " |\n", 0},
		{"四列表格每格超长", func() string {
			cell := strings.Repeat("单元格里的长文本。", 120)
			return "| A | B | C | D |\n| --- | --- | --- | --- |\n| " + cell + " | " + cell + " | " + cell + " | " + cell + " |\n"
		}(), 0},
		{"引用里嵌表格", "> | A | B |\n> | --- | --- |\n> | 1 | 2 |\n", 1},
		{"列表里嵌代码与引用", "- 项一\n\n  ```go\n  a := 1\n  ```\n\n  > 引用\n\n- 项二\n", 1},
		{"连续分隔线", strings.Repeat("---\n\n", 30), 1},
		{"只有换行", "\n\n\n", -1}, // -1 表示应当报 ErrEmptyContent
		{"只有空格", "   	  ", -1},
		{"原样 HTML", "<div>\n  <p>hi</p>\n</div>\n\n正文\n", 0},
		{"零宽与组合字符", "零宽\u200b字符 与组合 e\u0301 与 不间断空格\u00a0结尾\n", 1},
	}
	for _, c := range cases {
		out, err, panicked := qaRender(c.md, Options{AttachmentsRoot: t.TempDir()})
		if c.pages < 0 {
			if err == nil {
				t.Fatalf("%s: 应返回 ErrEmptyContent", c.name)
			}
			continue
		}
		if panicked != nil {
			t.Fatalf("%s: Render panic：%v", c.name, panicked)
		}
		if err != nil {
			t.Fatalf("%s: Render 失败：%v", c.name, err)
		}
		if !bytes.HasPrefix(out, []byte("%PDF-")) {
			t.Fatalf("%s: 输出不是 PDF", c.name)
		}
		if len(out) < 1024 {
			t.Fatalf("%s: PDF 过小：%d 字节", c.name, len(out))
		}
		pages := countPages(out)
		if pages < 1 {
			t.Fatalf("%s: 没有页面", c.name)
		}
		if c.pages > 0 && pages > c.pages {
			t.Fatalf("%s: 页数 %d 超过预期上限 %d", c.name, pages, c.pages)
		}
	}
}

// 非 BMP 字符（emoji / CJK 扩展 B 等 U+10000 以上）不能让导出崩掉：
// 理想行为是跳过字库里没有的字符并正常出 PDF，最差也要报错而不是 panic。
func TestQARenderNonBMPRunes(t *testing.T) {
	cases := []struct{ name, md string }{
		{"🙂 U+1F642", "笑 🙂 脸"},
		{"👍 U+1F44D", "点赞 👍"},
		{"🚀🚧 U+1F680", "🚀 上线 🚧 施工"},
		{"𠀀 U+20000 CJK 扩展 B", "𠀀 生僻字"},
		{"丽 U+2F800 兼容汉字", "丽"},
		{"标题里的 emoji", "# 上线 🚀 复盘\n\n正文\n"},
		{"代码块里的 emoji", "```\nconst a = '✅';\n```\n"},
		{"表格里的 emoji", "| 状态 | 说明 |\n| --- | --- |\n| ✅ | 通过 |\n"},
		{"列表里的 emoji", "- ✅ 已完成\n- ⏳ 进行中\n"},
	}
	for _, c := range cases {
		out, err, panicked := qaRender(c.md, Options{})
		if panicked != nil {
			t.Errorf("%s: Render panic：%v", c.name, panicked)
			continue
		}
		if err != nil {
			t.Errorf("%s: Render 返回错误：%v", c.name, err)
			continue
		}
		if !bytes.HasPrefix(out, []byte("%PDF-")) {
			t.Errorf("%s: 输出不是 PDF", c.name)
		}
	}
}

// FuzzQARender 用模糊测试兜一下排版器：任何输入都不该 panic，要么出 PDF 要么报 ErrEmptyContent。
// 运行：cd server && go test ./pdf/ -run=^$ -fuzz=FuzzQARender -fuzztime=30s
func FuzzQARender(f *testing.F) {
	seeds := []string{
		"# 标题\n\n正文\n",
		"| a | b |\n| --- | --- |\n| 1 | 2 |\n",
		"| a |\n| --- |\n",
		"- a\n  - b\n    - c\n",
		"> 引用\n>\n> > 嵌套\n",
		"```go\nfmt.Println(1)\n```\n",
		"![图](/attachments/x.png)\n",
		"![图](/attachments/../x.png)\n",
		"**粗** *斜* ~~删~~ `code` [链接](https://e.com)\n",
		"---\n",
		"<div>\nhtml\n</div>\n",
		"a\t\tb\n\n\n\nc\r\n",
		"| " + strings.Repeat("长", 20) + " |\n| --- |\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, md string) {
		out, err, panicked := qaRender(md, Options{})
		if panicked != nil {
			t.Fatalf("Render panic on %q: %v", md, panicked)
		}
		if err != nil {
			if !errors.Is(err, ErrEmptyContent) {
				t.Fatalf("Render 返回非预期错误 on %q: %v", md, err)
			}
			return
		}
		if !bytes.HasPrefix(out, []byte("%PDF-")) {
			t.Fatalf("输出不是 PDF on %q", md)
		}
	})
}

// 路径穿越 / 非法图片目标：一个都不能读到附件目录之外的文件。
func TestQALoadAttachmentTraversalVariants(t *testing.T) {
	root := writeTestPNG(t, "ok.png")
	outside := filepath.Join(filepath.Dir(root), "outside.png")
	if err := os.WriteFile(outside, []byte("not an image"), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	r := &renderer{opts: Options{AttachmentsRoot: root}}
	bad := []string{
		"/attachments/../outside.png",
		"/attachments/./../outside.png",
		"/attachments/..%2Foutside.png",
		"/attachments/%2e%2e/outside.png",
		"/attachments/%2e%2e%2foutside.png",
		"/attachments/sub/../../outside.png",
		"/attachments/..\\outside.png",
		"attachments/../outside.png",
		"/attachments/ok.png/../../../outside.png",
		"/attachments/x.png%00.txt", // NUL 字节
		"//attachments/ok.png",      // 以 // 开头按外链拒绝
	}
	for _, dest := range bad {
		tp, data, ok := r.loadAttachment(dest)
		if ok {
			t.Fatalf("不应读取 %q：tp=%q len=%d", dest, tp, len(data))
		}
	}
	// 以下写法都应解析到附件目录内的 ok.png：查询串 / 锚点被剥离、前后空白被 trim。
	// 注意 "?x=1/../../outside.png" 整体属于查询串，会被丢掉，所以仍只读 ok.png（安全）。
	for _, dest := range []string{
		"/attachments/ok.png?v=1",
		"/attachments/ok.png#frag",
		" /attachments/ok.png ",
		"/attachments/ok.png?x=1/../../outside.png",
	} {
		if _, _, ok := r.loadAttachment(dest); !ok {
			t.Fatalf("%q 应解析到附件目录内的 ok.png", dest)
		}
	}
}

// 并发渲染：字体只解压一次（sync.Once），多个 goroutine 同时渲染都要拿到合法 PDF。
func TestQARenderConcurrent(t *testing.T) {
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	outs := make([][]byte, n)
	md := "# 并发\n\n" + strings.Repeat("并发渲染的一段中文正文，里面还有 `code` 与 **粗体**。\n\n", 20)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out, err := Render(md, Options{})
			errs[i], outs[i] = err, out
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d: %v", i, errs[i])
		}
		if !bytes.HasPrefix(outs[i], []byte("%PDF-")) {
			t.Fatalf("goroutine %d: 输出不是 PDF", i)
		}
	}
	for i := 1; i < n; i++ {
		if len(outs[i]) != len(outs[0]) {
			t.Fatalf("goroutine %d 输出长度 %d 与 %d 不一致（并发下状态被污染）", i, len(outs[i]), len(outs[0]))
		}
	}
}

// 同一正文重复渲染应得到同体积输出（渲染器没有跨次状态残留）。
func TestQARenderIsRepeatable(t *testing.T) {
	a, err := Render(sampleNote, Options{})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	b, err := Render(sampleNote, Options{})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if len(a) != len(b) {
		t.Fatalf("两次渲染体积不一致：%d vs %d", len(a), len(b))
	}
}
