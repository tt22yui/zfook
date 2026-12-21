package pdf

import (
	"strings"
	"unicode"

	"github.com/rivo/uniseg"
	"github.com/yuin/goldmark/ast"
	extensionast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/util"
)

/* ---------------- 行内样式 ---------------- */

type spanFlags uint8

const (
	flagBold      spanFlags = 1 << iota // **粗体**（用内嵌的 700 字重）
	flagItalic                          // *斜体*（没有斜体字重，回退正体）
	flagCode                            // `行内代码`
	flagLink                            // 链接文字
	flagStrike                          // ~~删除线~~
	flagMuted                           // 灰色占位文字（图片 / 空白提示）
	flagSoftBreak                       // 段内软换行（收集阶段使用）
	flagHardBreak                       // 硬换行（收集阶段使用）
)

// span 是一段同样式文本，由行内节点展开得到。
type span struct {
	text  string
	flags spanFlags
}

// lineSpan 是排好行后的一段文本（同一行里样式不同的片段）。
// emoji != "" 时这段不是文字而是一张 emoji 位图，emojiW 是它在行里的绘制宽度（mm）。
type lineSpan struct {
	text   string
	flags  spanFlags
	emoji  string
	emojiW float64
}

// 行首禁则：这些标点不能出现在行首，排版时与前一个词元合并。
const noBreakBefore = "、。，；：？！）】》」』”’%….,;:?!)]}"

// 行尾禁则：开括号 / 开引号后不换行。
const noBreakAfter = "（【《「『“‘([{"

// collectSpans 把 n 的行内子节点展开成同样式文本片段，并处理段内换行。
func (r *renderer) collectSpans(n ast.Node) []span {
	out := make([]span, 0, 8)
	r.walkInline(n, 0, &out)
	return mergeSoftBreaks(out)
}

// walkInline 递归展开行内节点。
func (r *renderer) walkInline(n ast.Node, flags spanFlags, out *[]span) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch t := c.(type) {
		case *ast.Text:
			val := string(t.Segment.Value(r.src))
			if !t.IsRaw() {
				val = string(util.UnescapePunctuations([]byte(val)))
			}
			val = strings.TrimRight(val, "\n")
			if val != "" {
				*out = append(*out, span{text: val, flags: flags})
			}
			if t.HardLineBreak() {
				*out = append(*out, span{text: "\n", flags: flags | flagHardBreak})
			} else if t.SoftLineBreak() {
				*out = append(*out, span{flags: flags | flagSoftBreak})
			}
		case *ast.String:
			if len(t.Value) > 0 {
				*out = append(*out, span{text: string(t.Value), flags: flags})
			}
		case *ast.CodeSpan:
			if txt := string(t.Text(r.src)); txt != "" {
				*out = append(*out, span{text: txt, flags: flags | flagCode})
			}
		case *ast.Emphasis:
			f := flags
			if t.Level >= 2 {
				f |= flagBold
			} else {
				f |= flagItalic
			}
			r.walkInline(t, f, out)
		case *ast.Link:
			r.walkInline(t, flags|flagLink, out)
		case *ast.AutoLink:
			if txt := strings.TrimSpace(string(t.Text(r.src))); txt != "" {
				*out = append(*out, span{text: txt, flags: flags | flagLink})
			}
		case *ast.Image:
			*out = append(*out, span{text: imagePlaceholderLabel(altOf(t, r.src)), flags: flags | flagMuted})
		case *ast.RawHTML:
			// 原样 HTML 标签不进 PDF（没有 HTML 引擎）
		default:
			if c.Kind() == extensionast.KindStrikethrough {
				r.walkInline(c, flags|flagStrike, out)
				continue
			}
			// 未知行内节点：继续下钻，别把文字丢了
			r.walkInline(c, flags, out)
		}
	}
}

// mergeSoftBreaks 把源码里的软换行变成空格；中文之间的换行不留空格。
func mergeSoftBreaks(in []span) []span {
	out := make([]span, 0, len(in))
	for i, s := range in {
		if s.flags&flagSoftBreak != 0 && s.text == "" {
			prev := lastRuneOf(out)
			next := firstRuneOf(in[i+1:])
			if isWide(prev) && isWide(next) {
				continue
			}
			out = append(out, span{text: " ", flags: s.flags &^ flagSoftBreak})
			continue
		}
		out = append(out, s)
	}
	return out
}

// lastRuneOf 取片段集合里最后一个非空文字片段的末字符。
func lastRuneOf(spans []span) rune {
	for i := len(spans) - 1; i >= 0; i-- {
		if s := spans[i].text; s != "" {
			rs := []rune(s)
			return rs[len(rs)-1]
		}
	}
	return 0
}

// firstRuneOf 取片段集合里第一个非空文字片段的首字符。
func firstRuneOf(spans []span) rune {
	for _, s := range spans {
		if s.text != "" {
			return []rune(s.text)[0]
		}
	}
	return 0
}

// isWide 判断是否全角字符（CJK 汉字 / 假名 / 全角标点等）。全角字符之间允许任意断行。
func isWide(c rune) bool {
	return c >= 0x2E80
}

/* ---------------- 词元化与折行 ---------------- */

// token 是不可再分的排版单元：一个全角字符、一个西文单词、一个空白
// 或一个 emoji（emoji != "" 时代替文字，由词元宽度与贴图渲染负责）。
type token struct {
	text  string
	flags spanFlags
	space bool   // 纯空白词元：行首丢弃，行尾悬浮时丢弃
	emoji string // emoji 资源名（不为空时 text 为空，绘制阶段贴位图）
}

// buildTokens 把同样式片段切成可断行的词元序列。
// 普通文字在这里统一过滤非 BMP 字符（生僻字等），保证词元、宽度、发给 fpdf 的
// 字符串里都不会出现 r > 0xFFFF 的字符；Twemoji 收录的 emoji 则转成 emoji 词元贴图。
func buildTokens(spans []span) []token { return buildTokensWith(spans, true) }

// buildTokensWith 同 buildTokens；allowEmoji=false 时不做 emoji 识别
// （代码块保持原样：emoji 按非 BMP 字符丢掉，不贴图）。
func buildTokensWith(spans []span, allowEmoji bool) []token {
	out := make([]token, 0, len(spans)*2)
	glue := false // 上一个字符是开括号 / 开引号：禁止在其后断行

	add := func(text string, flags spanFlags) {
		if text == "" {
			return
		}
		out = append(out, token{text: text, flags: flags})
	}
	merge := func(text string, flags spanFlags) {
		if n := len(out); n > 0 && out[n-1].text != "\n" && !out[n-1].space && out[n-1].emoji == "" {
			out[n-1].text += text
			return
		}
		add(text, flags)
	}

	// emitText 把一段纯文字切成词元（全角逐字、西文按词、空白压缩）。
	emitText := func(text string, flags spanFlags) {
		rs := []rune(text)
		for i := 0; i < len(rs); {
			c := rs[i]
			if unicode.IsSpace(c) {
				j := i
				for j < len(rs) && unicode.IsSpace(rs[j]) {
					j++
				}
				// 连续空白压成一个空格词元；行首（前面没有内容）不产生词元
				if n := len(out); n > 0 && !out[n-1].space && out[n-1].text != "\n" && out[n-1].emoji == "" {
					out = append(out, token{text: " ", flags: flags, space: true})
				}
				glue = false
				i = j
				continue
			}
			if isWide(c) {
				if glue || strings.ContainsRune(noBreakBefore, c) {
					merge(string(c), flags)
				} else {
					add(string(c), flags)
				}
				glue = strings.ContainsRune(noBreakAfter, c)
				i++
				continue
			}
			// 西文单词：连续的非空白、非全角字符算一个词元
			j := i
			for j < len(rs) && !unicode.IsSpace(rs[j]) && !isWide(rs[j]) {
				j++
			}
			word := string(rs[i:j])
			if glue || strings.IndexByte(noBreakBefore, word[0]) >= 0 {
				merge(word, flags)
			} else {
				add(word, flags)
			}
			glue = strings.IndexByte(noBreakAfter, word[len(word)-1]) >= 0
			i = j
		}
	}

	for _, s := range spans {
		if s.flags&flagHardBreak != 0 {
			add("\n", s.flags)
			glue = false
			continue
		}
		// 纯 ASCII 不可能有 emoji（键帽 / 变体选择符 / ZWJ 都是非 ASCII），直接走老路
		if !allowEmoji || !mayContainEmoji(s.text) {
			emitText(sanitizeText(s.text), s.flags)
			continue
		}
		// 按 grapheme cluster 切：emoji 组合（肤色 / ZWJ / 键帽 / 国旗）必须整簇判断
		var buf strings.Builder
		gr := uniseg.NewGraphemes(s.text)
		for gr.Next() {
			cl := gr.Str()
			if name := emojiAssetName(cl); name != "" {
				if buf.Len() > 0 {
					emitText(sanitizeText(buf.String()), s.flags)
					buf.Reset()
				}
				// emoji 词元独立成 token：不参与 merge，也不受禁则粘连
				out = append(out, token{emoji: name, flags: s.flags})
				glue = false
				continue
			}
			buf.WriteString(cl)
		}
		if buf.Len() > 0 {
			emitText(sanitizeText(buf.String()), s.flags)
		}
	}
	return out
}

// wrapTokens 按可用宽度把词元排成行。保证推进（不会空转）。
func (r *renderer) wrapTokens(tokens []token, base, maxWidth float64) [][]lineSpan {
	// 容器窄到极限（超多列的表格）时不再抬高可用宽度：抬高只会让文字越出单元格边框。
	// 折行一定能推进（单个词元再宽也会被 hardSplit 成逐字一行）。
	if maxWidth < 0.5 {
		maxWidth = 0.5
	}
	lines := make([][]lineSpan, 0, 8)
	cur := make([]lineSpan, 0, 16)
	curW := 0.0

	flush := func() {
		cur = trimTrailingSpace(cur)
		lines = append(lines, cur)
		cur = make([]lineSpan, 0, 16)
		curW = 0
	}

	for i := 0; i < len(tokens); {
		t := tokens[i]
		if t.text == "\n" {
			flush()
			i++
			continue
		}
		style, size := r.spanFont(t.flags, base)
		// emoji 词元：宽度 = 字号 × 1.12，按普通词元参与断行；不参与 hardSplit。
		// 极窄容器（超多列表格的列）连一个 emoji 都放不下时，等比缩小绘制宽度到可用宽，
		// 保证既不越框也一定推进（不死循环）。
		if t.emoji != "" {
			w := r.emojiWidth(size)
			if w > maxWidth {
				w = maxWidth
			}
			if curW+w <= maxWidth || len(cur) == 0 {
				cur = append(cur, lineSpan{emoji: t.emoji, emojiW: w, flags: t.flags})
				curW += w
				i++
				continue
			}
			if hasContent(cur) {
				flush()
			} else {
				cur = cur[:0]
				curW = 0
			}
			continue
		}
		w := r.textWidth(t.text, style, size)
		if t.space {
			// 行首空白丢弃；放不下的行尾空白也丢弃
			if len(cur) == 0 || curW+w > maxWidth {
				i++
				continue
			}
			cur = appendLineSpan(cur, t, 0)
			curW += w
			i++
			continue
		}
		if curW+w <= maxWidth {
			cur = appendLineSpan(cur, t, 0)
			curW += w
			i++
			continue
		}
		if len(cur) > 0 {
			// 换行后重新评估同一个词元（此时 cur 为空，必然推进）
			if hasContent(cur) {
				flush()
			} else {
				cur = cur[:0]
				curW = 0
			}
			continue
		}
		// 单个词元比整行还宽：按字符硬切
		pieces := r.hardSplit(t.text, style, size, maxWidth)
		for k, p := range pieces {
			if k > 0 {
				flush()
			}
			cur = appendLineSpan(cur, token{text: p, flags: t.flags}, 0)
			curW = r.textWidth(p, style, size)
		}
		i++
	}
	if len(cur) > 0 {
		flush()
	}
	return lines
}

// appendLineSpan 追加一段文本；样式相同就并进当前片段（少画几个 Cell）。
// emoji 片段永远独立成段（不并进文字，也不让文字并进来）。
func appendLineSpan(cur []lineSpan, t token, emojiW float64) []lineSpan {
	if t.emoji != "" {
		return append(cur, lineSpan{emoji: t.emoji, emojiW: emojiW, flags: t.flags})
	}
	if n := len(cur); n > 0 && cur[n-1].flags == t.flags && cur[n-1].emoji == "" {
		cur[n-1].text += t.text
		return cur
	}
	return append(cur, lineSpan{text: t.text, flags: t.flags})
}

// trimTrailingSpace 去掉行尾的空白片段（emoji 片段不算空白）。
func trimTrailingSpace(spans []lineSpan) []lineSpan {
	for len(spans) > 0 {
		last := spans[len(spans)-1]
		if last.emoji != "" {
			break
		}
		trimmed := strings.TrimRight(last.text, " \t")
		if trimmed == "" {
			spans = spans[:len(spans)-1]
			continue
		}
		spans[len(spans)-1].text = trimmed
		break
	}
	return spans
}

// hasContent 行里是否有可见内容（不只是空白；emoji 也算内容）。
func hasContent(spans []lineSpan) bool {
	for _, s := range spans {
		if s.emoji != "" || strings.TrimSpace(s.text) != "" {
			return true
		}
	}
	return false
}

// hardSplit 把一个超宽词元按字符切成若干段，每段不超过 maxWidth。
// 至少返回一段，保证调用方一定能推进。
func (r *renderer) hardSplit(text, style string, size, maxWidth float64) []string {
	out := make([]string, 0, 2)
	cur := make([]rune, 0, 16)
	curW := 0.0
	for _, c := range text {
		cw := r.textWidth(string(c), style, size)
		if len(cur) > 0 && curW+cw > maxWidth {
			out = append(out, string(cur))
			cur = cur[:0]
			curW = 0
		}
		cur = append(cur, c)
		curW += cw
	}
	if len(cur) > 0 {
		out = append(out, string(cur))
	}
	if len(out) == 0 {
		out = append(out, text)
	}
	return out
}

/* ---------------- 行内绘制 ---------------- */

// lineOpts 一行文本的排版参数。
type lineOpts struct {
	base      float64 // 基准字号 pt（决定基线与行内代码底色）
	lh        float64 // 行高 mm
	x         float64 // 行左边界
	width     float64 // 行可用宽度（对齐用）
	align     string  // "L" / "C" / "R"
	inlineBox bool    // 行内代码是否画浅底
	color     *rgb    // 固定文字颜色；nil 时按样式自动取
}

// spanFont 由片段样式推出发给 fpdf 的字重与字号。
// 斜体没有独立字重，回退到正体（视觉差异靠上下文的强调语气承担）。
func (r *renderer) spanFont(flags spanFlags, base float64) (style string, size float64) {
	style = ""
	if flags&flagBold != 0 {
		style = styleBold
	}
	size = base
	if flags&flagCode != 0 {
		size = base * 0.9
	}
	return style, size
}

// spanColor 由片段样式推出文字颜色。
func (r *renderer) spanColor(flags spanFlags, override *rgb) rgb {
	if override != nil {
		return *override
	}
	switch {
	case flags&flagMuted != 0:
		return colMute
	case flags&flagLink != 0:
		return colAccent
	case r.gray > 0:
		return colDim
	default:
		return colText
	}
}

// drawLines 逐行绘制（自动分页）并推进纵向游标。
func (r *renderer) drawLines(lines [][]lineSpan, o lineOpts) {
	if o.lh <= 0 {
		o.lh = pt2mm(o.base * bodyRatio)
	}
	for _, ln := range lines {
		r.ensure(o.lh)
		r.drawLineInBox(ln, o.x, r.y, o.width, o)
		r.y += o.lh
	}
}

// spanWidth 一个行内片段的宽度：文字按字宽算，emoji 用排好的绘制宽度。
// 与 wrapTokens 的量宽保持同一套公式，折行结果才和实际绘制对得上。
func (r *renderer) spanWidth(s lineSpan, base float64) float64 {
	style, size := r.spanFont(s.flags, base)
	if s.emoji != "" {
		if s.emojiW > 0 {
			return s.emojiW
		}
		return r.emojiWidth(size)
	}
	return r.textWidth(s.text, style, size)
}

// drawLineInBox 在 [x, x+width] 内按 o.align 画一行（不推进游标、不分页）。
func (r *renderer) drawLineInBox(spans []lineSpan, x, y, width float64, o lineOpts) {
	w := 0.0
	for _, s := range spans {
		w += r.spanWidth(s, o.base)
	}
	start := x
	switch o.align {
	case "C":
		start = x + (width-w)/2
	case "R":
		start = x + width - w
	}
	if start < x {
		start = x
	}
	r.drawLineSpansAt(spans, start, y, o)
}

// drawLineSpansAt 在 y 处从左到右画一串片段，返回行尾 x 坐标。
//
// 基线：fpdf 的 Cell 把基线放在 y + 0.5*h + 0.3*字号，
// 混排不同字号时用 0.3*(基准字号-本段字号) 补偿，保证同一行基线对齐。
func (r *renderer) drawLineSpansAt(spans []lineSpan, x, y float64, o lineOpts) float64 {
	for _, s := range spans {
		// emoji 片段：贴位图，宽度与折行阶段一致；不参与下划线 / 删除线等文字装饰
		if s.emoji != "" {
			_, esize := r.spanFont(s.flags, o.base)
			w := s.emojiW
			if w <= 0 {
				w = r.emojiWidth(esize)
			}
			r.drawEmoji(s.emoji, x, y, w, esize, o)
			if x+w > r.widestText {
				r.widestText = x + w
			}
			x += w
			continue
		}
		text := sanitizeText(s.text)
		if text == "" {
			continue
		}
		style, size := r.spanFont(s.flags, o.base)
		w := r.textWidth(text, style, size)
		if s.flags&flagCode != 0 && o.inlineBox {
			r.fillRect(x-0.35, y+o.lh*0.14, w+0.7, o.lh*0.72, colPanel)
		}
		r.useFont(style, size)
		r.setText(r.spanColor(s.flags, o.color))
		r.pdf.SetXY(x, y+0.3*(pt2mm(o.base)-pt2mm(size)))
		r.pdf.CellFormat(w, o.lh, text, "", 0, "L", false, 0, "")
		if x+w > r.widestText {
			r.widestText = x + w
		}
		baseline := y + 0.5*o.lh + 0.3*pt2mm(size)
		if s.flags&flagLink != 0 {
			r.hline(x, x+w, baseline+0.35, colAccent, 0.15)
		}
		if s.flags&flagStrike != 0 {
			r.hline(x, x+w, baseline-0.3*pt2mm(size), r.spanColor(s.flags, o.color), 0.15)
		}
		x += w
	}
	return x
}
