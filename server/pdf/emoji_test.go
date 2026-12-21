package pdf

import (
	"bytes"
	"strings"
	"testing"

	"github.com/go-pdf/fpdf"
)

// ================= emoji 资源名解析 =================

func TestEmojiAssetNameMapping(t *testing.T) {
	cases := []struct {
		name    string
		cluster string
		want    string
	}{
		{"单码位 emoji", "😀", "1f600"},
		{"肤色修饰", "👍🏽", "1f44d-1f3fd"},
		{"ZWJ 家庭", "👨‍👩‍👧", "1f468-200d-1f469-200d-1f467"},
		{"键帽（带 FE0F）", "1️⃣", "31-20e3"},
		{"键帽（不带 FE0F）", "1⃣", "31-20e3"},
		{"国旗", "🇨🇳", "1f1e8-1f1f3"},
		{"BMP emoji ✅", "✅", "2705"},
		{"带 FE0F 的心 ❤️", "❤️", "2764"},
		{"不带 FE0F 的心 ❤", "❤", "2764"},
		{"ZWJ 彩虹旗（名字里带 fe0f）", "🏳️‍🌈", "1f3f3-fe0f-200d-1f308"},
		{"笑哭", "😂", "1f602"},
		{"🤣", "🤣", "1f923"},
		// 以下都不该被当成 emoji（保持原有文字排版）
		{"汉字", "中", ""},
		{"ASCII", "a", ""},
		{"CJK 扩展 B 生僻字", "𠀀", ""},
		{"文字形态的 ©", "©", ""},
		{"带 FE0F 的 ©️", "©️", "a9"},
		{"箭头 →", "→", ""},
		{"带圈数字 ①", "①", ""},
		{"显式文字形态 FE0E", "\u2764\uFE0E", ""},
		{"空串", "", ""},
	}
	for _, c := range cases {
		if got := emojiAssetName(c.cluster); got != c.want {
			t.Errorf("%s: emojiAssetName(%q) = %q，期望 %q", c.name, c.cluster, got, c.want)
		}
	}
}

// Twemoji 也没收录的 emoji 码位：解析结果必须为空（调用方按普通文字处理、最终被丢掉），不能 panic。
func TestEmojiAssetNameUnknownCodepoint(t *testing.T) {
	idx := emojiIndexLoad()
	missing := ""
	for r := rune(0x1F000); r <= 0x1FAFF; r++ {
		if _, ok := idx.names[emojiKey([]rune{r})]; !ok {
			missing = string(r)
			break
		}
	}
	if missing == "" {
		t.Skip("emoji 区已全量收录，无法构造「未收录码位」用例")
	}
	if got := emojiAssetName(missing); got != "" {
		t.Fatalf("未收录的 emoji（U+%X）解析出了资源名 %q", []rune(missing)[0], got)
	}
	// 未收录的 emoji 出现在正文里：不 panic，也不影响其余文字
	out, err := Render("前"+missing+"后\n", Options{})
	if err != nil {
		t.Fatalf("Render 含未收录 emoji 的文档失败：%v", err)
	}
	if !bytes.HasPrefix(out, []byte("%PDF-")) {
		t.Fatalf("输出不是 PDF")
	}
}

// 内嵌资源必须能被 fpdf 正常解析（fpdf 的错误是粘性的，一张坏图会把整份导出变成 500）。
func TestEmbeddedEmojiAssetsParse(t *testing.T) {
	if testing.Short() {
		t.Skip("-short 跳过全量 emoji 资源解析")
	}
	idx := emojiIndexLoad()
	if len(idx.names) < 100 {
		t.Fatalf("内嵌 emoji 资源只有 %d 张，资源没打包进来？", len(idx.names))
	}
	probe := fpdf.New("P", "mm", "A4", "")
	bad := make([]string, 0, 4)
	for name := range idx.names {
		data, err := emojiAssets.ReadFile(emojiDir + name + ".png")
		if err != nil || len(data) == 0 {
			bad = append(bad, name+": 读取失败")
			continue
		}
		p := fpdf.New("P", "mm", "A4", "")
		if info := p.RegisterImageOptionsReader("p", fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(data)); info == nil || p.Error() != nil {
			bad = append(bad, name+": "+errString(p.Error()))
		}
	}
	_ = probe
	if len(bad) > 0 {
		t.Fatalf("%d 张 emoji 资源解析失败，例如 %v", len(bad), bad[:min(len(bad), 5)])
	}
}

func errString(err error) string {
	if err == nil {
		return "ok"
	}
	return err.Error()
}

// ================= 词元化 =================

func TestEmojiTokens(t *testing.T) {
	toks := buildTokens([]span{{text: "中文🙂测试 👍🏽"}})
	emoji := make([]string, 0, 2)
	var text strings.Builder
	for _, tk := range toks {
		if tk.emoji != "" {
			emoji = append(emoji, tk.emoji)
			if tk.text != "" {
				t.Errorf("emoji 词元不该带文字：%q", tk.text)
			}
			continue
		}
		text.WriteString(tk.text)
	}
	if len(emoji) != 2 || emoji[0] != "1f642" || emoji[1] != "1f44d-1f3fd" {
		t.Fatalf("emoji 词元 = %v，期望 [1f642 1f44d-1f3fd]", emoji)
	}
	if got := text.String(); got != "中文测试 " {
		t.Fatalf("文字部分 = %q，期望 %q", got, "中文测试 ")
	}
}

// 西文单词不会因为中间夹了 emoji 被拆成逐字符词元（否则会在词中断行）。
func TestEmojiKeepsLatinWordWhole(t *testing.T) {
	toks := buildTokens([]span{{text: "supercali🙂fragilistic"}})
	texts := make([]string, 0, 4)
	for _, tk := range toks {
		if tk.emoji == "" {
			texts = append(texts, tk.text)
		}
	}
	// 允许被 emoji 切成两段，但每段都必须是完整的连续子串，不能逐字符碎掉
	if len(texts) != 2 {
		t.Fatalf("emoji 两侧的西文被切成了 %d 段：%v", len(texts), texts)
	}
	if texts[0] != "supercali" || texts[1] != "fragilistic" {
		t.Fatalf("西文词元 = %v", texts)
	}
}

// 代码块 / 显式关掉 emoji 识别的场景：emoji 仍然按「非 BMP 字符丢掉」，不产生 emoji 词元。
func TestBuildTokensWithoutEmoji(t *testing.T) {
	toks := buildTokensWith([]span{{text: "中文🙂✅测试"}}, false)
	var text strings.Builder
	for _, tk := range toks {
		if tk.emoji != "" {
			t.Fatalf("allowEmoji=false 仍产生了 emoji 词元：%s", tk.emoji)
		}
		text.WriteString(tk.text)
	}
	// 🙂 是非 BMP → 丢掉；✅（U+2705，BMP）保留为普通文字
	if got := text.String(); got != "中文✅测试" {
		t.Fatalf("文字 = %q，期望 %q", got, "中文✅测试")
	}
}

// ================= 折行 =================

func TestEmojiWrapStaysInWidth(t *testing.T) {
	r := qaRenderer(t)
	inputs := []string{
		strings.Repeat("🙂", 40),
		"中文🙂混排✅测试" + strings.Repeat("👍🏽", 12),
		strings.Repeat("emoji 🙂 between words ", 12),
		strings.Repeat("👨‍👩‍👧", 20),
	}
	// 只校验「放得下一个字」的容器：比单个字符还窄时（超多列表格的列）
	// 版式上允许一字一行越出可用宽（那是既有限制），由 TestEmojiWrapNarrowColumnTerminates 兜底。
	for _, maxW := range []float64{178, 60, 20.5, 12} {
		for i, in := range inputs {
			lines := r.wrapTokens(buildTokens([]span{{text: in}}), bodySize, maxW)
			if len(lines) == 0 {
				t.Fatalf("maxW=%.1f case %d：没有排到任何行", maxW, i)
			}
			for _, ln := range lines {
				w := 0.0
				for _, s := range ln {
					w += r.spanWidth(s, bodySize)
				}
				if w > maxW+0.05 {
					t.Errorf("maxW=%.1f case %d：一行宽 %.2fmm 越界（%v）", maxW, i, w, ln)
				}
			}
		}
	}
}

// 极窄容器（超多列表格的列）：连一个 emoji 都放不下时要缩到可用宽，且必须推进（不死循环）。
func TestEmojiWrapNarrowColumnTerminates(t *testing.T) {
	r := qaRenderer(t)
	for _, maxW := range []float64{0.5, 0.8, 1.5, 3} {
		toks := buildTokens([]span{{text: strings.Repeat("🙂", 6)}})
		lines := r.wrapTokens(toks, cellSize, maxW)
		if len(lines) == 0 {
			t.Fatalf("maxW=%.2f：没有排到任何行", maxW)
		}
		for _, ln := range lines {
			for _, s := range ln {
				if s.emoji == "" {
					continue
				}
				if s.emojiW > maxW+0.001 {
					t.Errorf("maxW=%.2f：emoji 宽 %.3fmm 超过可用宽", maxW, s.emojiW)
				}
				if s.emojiW <= 0 {
					t.Errorf("maxW=%.2f：emoji 宽 %.3fmm，必须为正", maxW, s.emojiW)
				}
			}
		}
	}
}

// emoji 后面跟行尾标点时，行尾裁剪不能把 emoji 片段当成空白删掉。
func TestEmojiNotTrimmedAsSpace(t *testing.T) {
	r := qaRenderer(t)
	lines := r.wrapTokens(buildTokens([]span{{text: "🙂  "}}), bodySize, 100)
	if len(lines) != 1 || len(lines[0]) == 0 || lines[0][0].emoji != "1f642" {
		t.Fatalf("行尾 emoji 被裁掉了：%v", lines)
	}
}

// ================= 绘制 / 整篇渲染 =================

// 含 emoji 的文档要出真 PDF，并且确实贴了图（PDF 里出现图片 XObject）。
func TestRenderEmojiDrawsImages(t *testing.T) {
	md := "# 上线 🚀 复盘\n\n正文 🙂 与 👍🏽 还有 👨‍👩‍👧 一家，结尾 ✅。\n\n" +
		"- ✅ 已完成\n- 🚧 施工中\n\n" +
		"| 状态 | 说明 |\n| --- | --- |\n| 🚀 | 已发布 🎉 |\n\n" +
		"> 引用里的 emoji ❤️\n"
	out, err := Render(md, Options{AttachmentsRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !bytes.HasPrefix(out, []byte("%PDF-")) {
		t.Fatalf("输出不是 PDF")
	}
	if n := bytes.Count(out, []byte("/Subtype /Image")); n < 5 {
		t.Fatalf("PDF 里只有 %d 个图片 XObject，emoji 没贴上", n)
	}
	if !bytes.Contains(out, []byte("/XObject")) {
		t.Fatalf("PDF 里没有 /XObject 资源")
	}
	if len(out) < 20<<10 {
		t.Fatalf("含 5+ 张 emoji 位图的 PDF 只有 %d 字节，图片可能没写进去", len(out))
	}
	// 同一份文档去掉 emoji 后体积明显更小（说明体积增长确实来自位图）
	plain := strings.NewReplacer("🚀", "", "🙂", "", "👍🏽", "", "👨‍👩‍👧", "", "✅", "", "🚧", "", "🎉", "", "❤️", "").Replace(md)
	small, err := Render(plain, Options{AttachmentsRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("Render(plain): %v", err)
	}
	if len(out) <= len(small) {
		t.Fatalf("含 emoji 的 PDF（%d 字节）不比纯文字版（%d 字节）大", len(out), len(small))
	}
}

// emoji 在标题 / 表格 / 引用里都要贴得下：不越版心、不越版心底边。
func TestRenderEmojiStaysInsideLayout(t *testing.T) {
	md := "# 🚀🚀 标题里一排 emoji\n\n" +
		strings.Repeat("正文 🙂 混排 ", 60) + "\n\n" +
		"| 🚀 | 说明 |\n| --- | --- |\n| ✅ | " + strings.Repeat("表格里的 emoji 😀 ", 40) + " |\n"
	r, err := newRenderer(md, Options{AttachmentsRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("newRenderer: %v", err)
	}
	if err := r.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if r.widestText > r.right+qaEpsilon {
		t.Errorf("emoji 绘制到 %.2fmm，越过右边距 %.2fmm", r.widestText, r.right)
	}
	if r.lowestDrawn > r.bottom+qaEpsilon {
		t.Errorf("绘制到 %.2fmm，越过版心底边 %.2fmm", r.lowestDrawn, r.bottom)
	}
}

// 表格单元格里的 emoji：列再窄也不能越出单元格 / 版心。
func TestRenderEmojiInManyColumns(t *testing.T) {
	var head, sep, row strings.Builder
	for i := 0; i < 12; i++ {
		head.WriteString("| 🚀列 ")
		sep.WriteString("| --- ")
		row.WriteString("| 🙂 值 👍🏽 ")
	}
	head.WriteString("|\n")
	sep.WriteString("|\n")
	row.WriteString("|\n")
	md := head.String() + sep.String() + row.String()

	r, err := newRenderer(md, Options{AttachmentsRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("newRenderer: %v", err)
	}
	if err := r.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if r.widestText > r.right+qaEpsilon {
		t.Errorf("表格里的 emoji 画到 %.2fmm，越过右边距 %.2fmm", r.widestText, r.right)
	}
	if r.page != 1 {
		t.Errorf("单行表格应该只占 1 页，实际 %d 页", r.page)
	}
}

// 没写 emoji 的文档：输出与之前一致（不引入图片 XObject、体积不变）。
func TestRenderPlainDocumentHasNoImage(t *testing.T) {
	md := "# 普通文档\n\n中文正文，混排 English words 与 `code`。\n\n| A | B |\n| --- | --- |\n| 1 | 2 |\n"
	out, err := Render(md, Options{})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if bytes.Contains(out, []byte("/Subtype /Image")) {
		t.Fatalf("纯文字文档里出现了图片对象")
	}
}
