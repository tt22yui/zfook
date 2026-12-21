package pdf

import (
	"bytes"
	"strings"
	"testing"
)

// qaEpsilon 版式越界判定容差（mm）：浮点累加误差要允许，真越界远超这个量级。
const qaEpsilon = 0.05

// ================= 修复 1：非 BMP 字符（emoji / 生僻字）不能再让渲染 panic =================

// hasNonBMP / sanitizeText 的契约：r > 0xFFFF 的字符一律剔除，BMP 内容原样保留。
func TestSanitizeTextDropsNonBMP(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"纯中文无变化", "项目复盘 · 2026", "项目复盘 · 2026"},
		{"空串", "", ""},
		{"emoji 在中间", "笑 🙂 脸", "笑  脸"},
		{"连续 emoji 只剩 BMP 的 ✅（U+2705）", "🚀🚧✅", "✅"},
		{"CJK 扩展 B", "𠀀 生僻字", " 生僻字"},
		{"兼容汉字 U+2F800", "丽", ""},
		{"emoji 结尾", "上线了 🎉", "上线了 "},
		{"BMP 边界字符 U+FFFF 不算越界", "中\uFFFF文", "中\uFFFF文"},
		{"零宽与组合字符不被误删", "零宽\u200b e\u0301 \u00a0", "零宽\u200b e\u0301 \u00a0"},
	}
	for _, c := range cases {
		if got := sanitizeText(c.in); got != c.want {
			t.Errorf("%s: sanitizeText(%q) = %q，期望 %q", c.name, c.in, got, c.want)
		}
	}
	for i := 0; i < len(cases); i++ {
		in := cases[i].in
		if has := hasNonBMP(in); has != (sanitizeText(in) != in) {
			t.Errorf("hasNonBMP(%q) = %v 与 sanitizeText 结果不一致", in, has)
		}
	}
	// sanitizeText 的产物不能再含非 BMP rune
	for _, c := range cases {
		for _, rn := range sanitizeText(c.in) {
			if rn > bmpMaxRune {
				t.Errorf("%s: 过滤后仍残留非 BMP rune U+%X", c.name, rn)
			}
		}
	}
}

// buildTokens / textWidth 与 fpdf 打交道，进入前必须已经没有非 BMP rune。
func TestTokenAndWidthIgnoreNonBMP(t *testing.T) {
	r := qaRenderer(t)
	in := "前🙂中𠀀文🚀后"
	toks := buildTokens([]span{{text: in}})
	var got strings.Builder
	for _, tk := range toks {
		got.WriteString(tk.text)
	}
	if s := got.String(); s != "前中文后" {
		t.Fatalf("buildTokens 过滤后 = %q，期望 %q", s, "前中文后")
	}
	for _, tk := range toks {
		for _, rn := range tk.text {
			if rn > bmpMaxRune {
				t.Fatalf("token 里残留非 BMP rune：U+%X", rn)
			}
		}
	}
	// 纯 emoji 的宽度为 0，且不能 panic
	if w := r.textWidth("🙂🚀𠀀", "", bodySize); w != 0 {
		t.Fatalf("非 BMP 字符宽度 = %v，期望 0", w)
	}
	// 折行同样不能 panic，且一个字符都不能丢
	lines := r.wrapTokens(toks, bodySize, 60)
	if len(lines) == 0 {
		t.Fatal("含 emoji 的文本没有排到任何行")
	}
	var flowed strings.Builder
	for _, ln := range lines {
		for _, s := range ln {
			flowed.WriteString(s.text)
		}
	}
	if flowed.String() != "前中文后" {
		t.Fatalf("折行后文本 = %q，期望 %q", flowed.String(), "前中文后")
	}
}

// 含 emoji / 生僻字的整篇文档必须 200 出真 PDF，而且不能是靠 recover 兜下来的错误。
func TestRenderNonBMPDocumentSucceeds(t *testing.T) {
	md := "# 上线 🚀 复盘\n\n正文 🙂 与 𠀀 生僻字 🚧。\n\n" +
		"- ✅ 完成\n- ⏳ 进行中\n\n" +
		"| 状态 | 说明 |\n| --- | --- |\n| ✅ | 通过 🎉 |\n\n" +
		"```go\nconst ok = '✅' // 🚀\n```\n"
	out, err := Render(md, Options{AttachmentsRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("Render 返回错误（说明非 BMP 没有被提前过滤）：%v", err)
	}
	if !bytes.HasPrefix(out, []byte("%PDF-")) {
		t.Fatalf("输出不是 PDF：%q", out[:min(len(out), 16)])
	}
	if len(out) < 1024 {
		t.Fatalf("PDF 过小：%d 字节", len(out))
	}
	if pages := countPages(out); pages < 1 {
		t.Fatalf("页数 = %d", pages)
	}
}

// Render 的 recover 兜底：实现里任何 panic 都要变成 error，不能抛到 HTTP 层变空 500。
func TestRenderRecoversFromPanic(t *testing.T) {
	orig := renderPDFImpl
	defer func() { renderPDFImpl = orig }()
	renderPDFImpl = func(string, Options) ([]byte, error) { panic("boom") }

	out, err := Render("正文\n", Options{})
	if err == nil {
		t.Fatal("panic 应该被转成 error")
	}
	if out != nil {
		t.Fatalf("panic 后不应该再返回字节：%d 字节", len(out))
	}
	msg := err.Error()
	if !strings.Contains(msg, "渲染内部错误") {
		t.Fatalf("错误信息 = %q，期望包含「渲染内部错误」", msg)
	}
	if !strings.Contains(msg, "boom") {
		t.Fatalf("错误信息 = %q，期望包含 panic 值", msg)
	}
	if strings.Contains(msg, "goroutine ") || strings.Contains(msg, ".go:") {
		t.Fatalf("错误信息里不该出现 panic 栈：%q", msg)
	}

	// 实现恢复后行为不变
	renderPDFImpl = orig
	if out, err := Render("# 标题\n\n正文\n", Options{}); err != nil || !bytes.HasPrefix(out, []byte("%PDF-")) {
		t.Fatalf("恢复实现后渲染失败：err=%v", err)
	}
}

// ================= 修复 2：超高表格行按行切片跨页，不越页底、不丢内容 =================

// tableLongTextDoc 复现 QA 的极端样例：每格约 600 / 900 字的表格。
func tableLongTextDoc(ncols, repeat int) string {
	cell := strings.Repeat("单元格里的长文本。", repeat)
	var head, sep, row strings.Builder
	for i := 0; i < ncols; i++ {
		head.WriteString("| 列" + string(rune('A'+i)) + " ")
		sep.WriteString("| --- ")
		row.WriteString("| " + cell + " ")
	}
	head.WriteString("|\n")
	sep.WriteString("|\n")
	row.WriteString("|\n")
	return head.String() + sep.String() + row.String()
}

// 超高表格行渲染后，绘制过的最低位置绝不能越过版心底边（r.bottom），否则会压住页脚。
func TestTallTableRowStaysAbovePageBottom(t *testing.T) {
	cases := []struct {
		name   string
		ncols  int
		repeat int
	}{
		{"4 列每格约 600 字", 4, 60},
		{"3 列每格约 900 字", 3, 90},
		{"2 列单格极长", 2, 200},
	}
	for _, c := range cases {
		md := tableLongTextDoc(c.ncols, c.repeat)
		r, err := newRenderer(md, Options{AttachmentsRoot: t.TempDir()})
		if err != nil {
			t.Fatalf("%s: newRenderer: %v", c.name, err)
		}
		if err := r.run(); err != nil {
			t.Fatalf("%s: run: %v", c.name, err)
		}
		if r.page < 2 {
			t.Fatalf("%s: 超高表格行必须跨页，实际只有 %d 页", c.name, r.page)
		}
		if r.lowestDrawn > r.bottom+qaEpsilon {
			t.Errorf("%s: 内容画到了 %.2fmm，越过版心底边 %.2fmm（页脚在 %.2fmm）",
				c.name, r.lowestDrawn, r.bottom, footerY)
		}
		if r.lowestDrawn >= footerY {
			t.Errorf("%s: 内容画到了 %.2fmm，压到页脚区域（%.2fmm）", c.name, r.lowestDrawn, footerY)
		}
		if r.widestText > r.right+qaEpsilon {
			t.Errorf("%s: 文字最右到了 %.2fmm，越过右边距 %.2fmm", c.name, r.widestText, r.right)
		}
	}
}

// 切片循环要覆盖该行的全部文本行：既不能漏字，也不能原地打转（死循环）。
func TestRowChunkEndCoversEveryLine(t *testing.T) {
	r := qaRenderer(t)
	const cellLH = 4.0
	padV := tablePadV
	for _, total := range []int{1, 2, 50, 137, 400} {
		covered := 0
		pages := 1
		for from, guard := 0, 0; from < total; {
			guard++
			if guard > total*2+10 {
				t.Fatalf("total=%d: 切片循环没有推进（from=%d）", total, from)
			}
			to := r.rowChunkEnd(from, total, cellLH, padV)
			if to <= from {
				// 与 renderTable 一致：放不下就换页，换页后必须能推进
				r.pageBreak()
				to = r.rowChunkEnd(from, total, cellLH, padV)
				pages++
				if to <= from {
					t.Fatalf("total=%d: 换页后仍放不下一行（from=%d, y=%.2f）", total, from, r.y)
				}
			}
			// 每片高度不能超出剩余版心高度
			if h := float64(to-from)*cellLH + 2*padV; r.y+h > r.bottom+qaEpsilon {
				t.Fatalf("total=%d: 第 %d 片高 %.2fmm 超出剩余版心（y=%.2f, bottom=%.2f）",
					total, covered, h, r.y, r.bottom)
			}
			r.y += float64(to-from)*cellLH + 2*padV
			covered += to - from
			from = to
			if from < total {
				r.pageBreak()
				pages++
			}
		}
		if covered != total {
			t.Fatalf("total=%d: 只画了 %d 行文本", total, covered)
		}
		if whole := float64(total)*cellLH + 2*padV; whole > r.bottom-r.top && pages < 2 {
			t.Fatalf("total=%d: 一行高 %.1fmm 放不进一页，应该分到多页，实际 %d 页", total, whole, pages)
		}
	}
}

// 切片取到的是连续的文本行，且不越界、不返回空切片以外的怪东西。
func TestSliceLines(t *testing.T) {
	mk := func(n int) [][]lineSpan {
		out := make([][]lineSpan, n)
		for i := range out {
			out[i] = []lineSpan{{text: string(rune('a' + i%26))}}
		}
		return out
	}
	lines := mk(5)
	if got := sliceLines(lines, 0, 5); len(got) != 5 {
		t.Fatalf("sliceLines(0,5) 长度 = %d", len(got))
	}
	if got := sliceLines(lines, 2, 4); len(got) != 2 || got[0][0].text != "c" || got[1][0].text != "d" {
		t.Fatalf("sliceLines(2,4) = %v", got)
	}
	if got := sliceLines(lines, 4, 99); len(got) != 1 {
		t.Fatalf("to 越界应裁剪到末尾：%v", got)
	}
	if got := sliceLines(lines, 3, 3); got != nil {
		t.Fatalf("空区间应返回 nil：%v", got)
	}
	if got := sliceLines(lines, 9, 12); got != nil {
		t.Fatalf("from 越界应返回 nil：%v", got)
	}
	if got := sliceLines(lines, -3, 2); len(got) != 2 {
		t.Fatalf("from 为负应按 0 处理：%v", got)
	}
	if got := sliceLines(nil, 0, 3); got != nil {
		t.Fatalf("nil 输入应返回 nil：%v", got)
	}
}

// ================= 修复 3：列很多的表格文字不能越出单元格 / 版心 =================

// 14 列是常规场景，内边距与字号必须保持不变（不能被这次修复带坏）。
func TestTableLayoutKeepsNormalCase(t *testing.T) {
	r := qaRenderer(t)
	natural := make([]float64, 14)
	for i := range natural {
		natural[i] = 4.0
	}
	lay := r.tableCellWidths(natural)
	if lay.padH != tablePadH {
		t.Errorf("14 列 padH = %.2f，期望保持 %.2f", lay.padH, tablePadH)
	}
	if lay.fontSize != cellSize {
		t.Errorf("14 列字号 = %.2f，期望保持 %.2f", lay.fontSize, cellSize)
	}
	sum := 0.0
	for j, w := range lay.widths {
		sum += w
		if w < tableMinColW-0.01 {
			t.Errorf("第 %d 列列宽 %.2fmm 小于最小列宽 %.2fmm", j, w, tableMinColW)
		}
		if lay.inner[j] > w+0.001 {
			t.Errorf("第 %d 列 inner %.3fmm 超过列宽 %.3fmm", j, lay.inner[j], w)
		}
		if lay.inner[j] <= 0 {
			t.Errorf("第 %d 列 inner = %.3fmm，不能是 0 或负", j, lay.inner[j])
		}
	}
	if sum > r.width()+0.01 {
		t.Errorf("列宽合计 %.2fmm 超过版心宽 %.2fmm", sum, r.width())
	}
}

// cellInner 永远不超过列宽本身（inner 越界正是文字越框的直接原因）。
func TestCellInnerNeverExceedsColumn(t *testing.T) {
	for _, colW := range []float64{0.05, 0.2, 0.5, 1, 2.3, 9, 40} {
		for _, padH := range []float64{0, 0.5, 1.8, 5, colW} {
			inner := cellInner(colW, padH)
			if inner > colW+0.001 {
				t.Errorf("cellInner(%.2f, %.2f) = %.3f，超过列宽", colW, padH, inner)
			}
			if inner <= 0 {
				t.Errorf("cellInner(%.2f, %.2f) = %.3f，必须为正", colW, padH, inner)
			}
		}
	}
}

// 30 列以上的表格：文字最右不能越出版心，也不能越出自己那一列的右边框。
func TestWideTableStaysInsidePage(t *testing.T) {
	for _, ncols := range []int{14, 20, 30, 40} {
		var head, sep, row strings.Builder
		for i := 0; i < ncols; i++ {
			head.WriteString("| 列" + strings.Repeat("甲", (i%3)+1) + " ")
			sep.WriteString("| --- ")
			row.WriteString("| 值" + strings.Repeat("乙", (i%5)+1) + " ")
		}
		head.WriteString("|\n")
		sep.WriteString("|\n")
		row.WriteString("|\n")
		md := head.String() + sep.String() + row.String()

		r, err := newRenderer(md, Options{AttachmentsRoot: t.TempDir()})
		if err != nil {
			t.Fatalf("%d 列: newRenderer: %v", ncols, err)
		}
		if err := r.run(); err != nil {
			t.Fatalf("%d 列: run: %v", ncols, err)
		}
		if r.widestText > r.right+qaEpsilon {
			t.Errorf("%d 列: 文字最右 %.2fmm 越过版心右边 %.2fmm", ncols, r.widestText, r.right)
		}
		if r.page != 1 {
			t.Errorf("%d 列: 单行表头 + 单行数据应该只占 1 页，实际 %d 页", ncols, r.page)
		}
	}
}

// 窄到放不下一个汉字的列：字号 / 内边距要收敛，inner 必须仍能排下一行（不为 0）。
func TestTableLayoutShrinksForManyColumns(t *testing.T) {
	r := qaRenderer(t)
	for _, ncols := range []int{30, 60, 120} {
		natural := make([]float64, ncols)
		for i := range natural {
			natural[i] = r.textWidth("值乙乙乙", "", cellSize)
		}
		lay := r.tableCellWidths(natural)
		if lay.padH > tablePadH+0.001 {
			t.Errorf("%d 列: padH = %.2f，超过常规值 %.2f", ncols, lay.padH, tablePadH)
		}
		if lay.padH < 0 {
			t.Errorf("%d 列: padH = %.2f，不能为负", ncols, lay.padH)
		}
		if lay.fontSize > cellSize+0.001 {
			t.Errorf("%d 列: 字号 = %.3f，不能大于常规 %.3f", ncols, lay.fontSize, cellSize)
		}
		sum := 0.0
		for j, w := range lay.widths {
			sum += w
			if lay.inner[j] > w+0.001 {
				t.Errorf("%d 列第 %d 列: inner %.3f > 列宽 %.3f", ncols, j, lay.inner[j], w)
			}
			if lay.inner[j] < cellMinInner-0.001 {
				t.Errorf("%d 列第 %d 列: inner %.3f 低于下限 %.3f", ncols, j, lay.inner[j], cellMinInner)
			}
		}
		if sum > r.width()+0.01 {
			t.Errorf("%d 列: 列宽合计 %.2f 超过版心宽 %.2f", ncols, sum, r.width())
		}
	}
}
