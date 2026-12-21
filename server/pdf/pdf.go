// Package pdf 把 Markdown 笔记渲染成 PDF（A4 纵向），供后台导出接口使用。
//
// 版式参照前端打印样式（web/src/styles.css 的 @media print 与 .md 规则）：
// 左右 16mm、上下 18mm 页边距，正文 11.5pt / 行距 1.7，标题 22/18/15/13/12pt，
// 引用左侧竖线 + 灰色文字，代码块浅灰底 + 细边框，表格表头浅灰底 + 细边框。
//
// 只使用内嵌的 Noto Sans SC（400 / 700 两个静态字重），不联网、不读系统字体目录。
package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/go-pdf/fpdf"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// ErrEmptyContent 表示正文为空（只有空白），没有可导出的内容。
var ErrEmptyContent = errors.New("空笔记无法导出 PDF")

// Options 控制渲染时用到的外部资源。
type Options struct {
	// AttachmentsRoot 附件目录（/attachments/... 图片从这里读）。
	// 为空时所有图片都渲染成占位文字。
	AttachmentsRoot string
}

const (
	// fontFamily 注册到 fpdf 的字族名（正体 / 粗体两个样式）。
	fontFamily = "noto"
	// styleBold 粗体样式名。斜体没有独立字重，统一回退到正体（见 renderer.spanFont）。
	styleBold = "B"

	pageWidth  = 210.0 // A4 宽 mm
	pageHeight = 297.0 // A4 高 mm

	marginLeft   = 16.0
	marginRight  = 16.0
	marginTop    = 18.0
	marginBottom = 18.0
	footerY      = 283.0 // 页脚区域顶部

	bodySize  = 11.5 // 正文字号 pt
	bodyRatio = 1.7  // 正文行距（倍字号）
	cellSize  = 10.5 // 表格单元格字号 pt
	codeSize  = 9.5  // 代码块字号 pt

	// pageAlias 页脚总页数占位符；fpdf 输出时统一替换成真实页数。
	pageAlias = "{zfook-nb}"
)

// maxBlockDepth 块级嵌套深度上限（防御畸形文档导致的超深递归）。
const maxBlockDepth = 24

// rgb 颜色（0-255）。
type rgb struct{ r, g, b int }

var (
	colText     = rgb{17, 17, 17}    // #111
	colDim      = rgb{68, 68, 68}    // #444（引用 / h4 h5）
	colMute     = rgb{102, 102, 102} // #666（占位文字）
	colAccent   = rgb{122, 84, 28}   // #7a541c（链接）
	colRule     = rgb{201, 197, 188} // #c9c5bc（分隔线 / 表格边框）
	colQuoteBar = rgb{185, 169, 142} // #b9a98e（引用竖线）
	colPanel    = rgb{243, 242, 239} // #f3f2ef（行内代码底色）
	colPanel2   = rgb{246, 246, 244} // #f6f6f4（代码块 / 表头底色）
	colBorder   = rgb{221, 221, 221} // #dddddd（代码块边框）
	colTableHdr = rgb{241, 240, 236} // 表头浅灰底
)

// mm 把 pt 换算成 mm（fpdf 的页面单位是 mm）。
func pt2mm(pt float64) float64 { return pt * 25.4 / 72 }

// Render 把 Markdown 正文渲染成 PDF 字节。
//
// 正文为空（仅空白）时返回 ErrEmptyContent；调用方应回 400。
// 渲染过程中的非致命问题（缺失图片、外链图片、未知节点等）只会退化成占位文字，不会返回错误。
//
// 兜底：第三方排版库（fpdf）在某些极端输入下会 panic（例如非 BMP 字符曾导致其
// CID 字体映射越界）。这里统一把任何 panic 转成 error，绝不让它抛到 HTTP 层变成空 500。
func Render(content string, opts Options) (out []byte, err error) {
	defer func() {
		if p := recover(); p != nil {
			out = nil
			err = fmt.Errorf("PDF 渲染内部错误: %v", p)
		}
	}()
	return renderPDFImpl(content, opts)
}

// renderPDFImpl 指向 Render 的排版实现。抽成变量有两个用途：让 Render 只剩下
// 「兜 panic」这一件事，以及让单元测试可以替换它来验证 panic 确实被转成 error。
// 生产代码不要给它赋值。
var renderPDFImpl = renderPDF

// renderPDF 是 Render 的实际排版流程（不含 panic 兜底，panic 由 Render 统一收敛）。
func renderPDF(content string, opts Options) ([]byte, error) {
	if strings.TrimSpace(content) == "" {
		return nil, ErrEmptyContent
	}
	r, err := newRenderer(content, opts)
	if err != nil {
		return nil, err
	}
	if err := r.run(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := r.pdf.Output(&buf); err != nil {
		return nil, fmt.Errorf("PDF 输出失败: %w", err)
	}
	if buf.Len() == 0 {
		return nil, errors.New("PDF 输出为空")
	}
	return buf.Bytes(), nil
}

// bmpMaxRune 是 Unicode 基本多文种平面（BMP）的最大码位。
//
// fpdf v0.9.0 给内嵌 UTF-8 字体生成 CID 映射时，用「最大用到的 rune」当作数组长度
// （generateCIDFontMap: cwLen := LastRune + 1，再拿它去索引长度 65536 的 font.Cw），
// 所以任何 r > 0xFFFF 的字符（emoji、CJK 扩展 B 生僻字、兼容汉字等）都会越界 panic。
// 内嵌字库本身也没有这些字形，因此进入排版前统一把它们过滤掉。
const bmpMaxRune = 0xFFFF

// hasNonBMP 字节级快速判断：UTF-8 里 r > 0xFFFF 一定是 4 字节序列（首字节 >= 0xF0）。
func hasNonBMP(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0xF0 {
			return true
		}
	}
	return false
}

// sanitizeText 过滤掉非 BMP 字符（emoji / 生僻字等字库与 fpdf 都放不下的字符），
// 其余内容原样保留；不含这类字符时零分配直接返回原串。
func sanitizeText(s string) string {
	if s == "" || !hasNonBMP(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, c := range s {
		if c > bmpMaxRune {
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

// quoteBar 引用块左侧的竖线。跨页时会被切成多段分别绘制。
type quoteBar struct {
	x  float64 // 竖线横向位置
	y0 float64 // 当前页上的起点
}

// renderer 维护排版游标与继承状态（缩进、引用灰色、紧凑列表）。
type renderer struct {
	pdf  *fpdf.Fpdf
	src  []byte
	opts Options

	left   float64 // 当前内容左边界（列表 / 引用会右移）
	right  float64 // 内容右边界
	top    float64 // 正文区上边界
	bottom float64 // 正文区下边界（超过就分页）
	y      float64 // 当前纵向游标
	page   int     // 当前页码（从 1 开始，分页时 +1）

	bars  []*quoteBar // 已打开的引用竖线
	gray  int         // >0：正文在引用块里，文字用灰色
	tight int         // >0：在紧凑列表项里，段落间距收紧

	curStyle string  // 最近一次 SetFont 的样式（相同则不再重复输出字体指令）
	curSize  float64 // 最近一次 SetFont 的字号
	imgSeq   int     // 图片注册名序号

	// lowestDrawn / widestText 记录绘制到达过的最低纵向位置与最右文字位置（mm）。
	// 正常排版下它们永远不越过版心底边 / 右边距；单元测试用这两个值盯住越界回归
	// （例如超高表格行溢出页底、超多列表格文字越出右边距）。
	lowestDrawn float64
	widestText  float64

	// emojiImgs 本次渲染里各 emoji 位图的注册状态（name → 是否可用），
	// 同一个 emoji 只读盘 + 注册一次。
	emojiImgs map[string]bool
}

// noteBottom 记录绘制到达的最低纵向位置（mm）。
func (r *renderer) noteBottom(y float64) {
	if y > r.lowestDrawn {
		r.lowestDrawn = y
	}
}

// newRenderer 建好 A4 文档、注册字体与页脚。
func newRenderer(content string, opts Options) (*renderer, error) {
	reg, bold, err := loadFonts()
	if err != nil {
		return nil, err
	}
	d := fpdf.New("P", "mm", "A4", "")
	d.SetMargins(marginLeft, marginTop, marginRight)
	d.SetCellMargin(0)
	d.SetAutoPageBreak(false, 0)
	d.AliasNbPages(pageAlias)
	d.AddUTF8FontFromBytes(fontFamily, "", reg)
	d.AddUTF8FontFromBytes(fontFamily, styleBold, bold)
	if err := d.Error(); err != nil {
		return nil, fmt.Errorf("初始化 PDF 失败: %w", err)
	}
	r := &renderer{
		pdf:     d,
		src:     []byte(content),
		opts:    opts,
		left:    marginLeft,
		right:   pageWidth - marginRight,
		top:     marginTop,
		bottom:  pageHeight - marginBottom,
		y:       marginTop,
		page:    1,
		curSize: -1,
	}
	d.SetFooterFunc(r.drawFooter)
	d.AddPage()
	return r, nil
}

// run 解析 Markdown 并排版全部块级节点。
func (r *renderer) run() error {
	md := goldmark.New(
		goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.Linkify, extension.TaskList),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	)
	doc := md.Parser().Parse(text.NewReader(r.src))
	r.renderBlocks(doc, 0)
	if err := r.pdf.Error(); err != nil {
		return fmt.Errorf("渲染 PDF 失败: %w", err)
	}
	return nil
}

/* ---------------- 版面基础设施 ---------------- */

// width 当前内容区宽度。
func (r *renderer) width() float64 {
	w := r.right - r.left
	if w < 10 {
		w = 10
	}
	return w
}

// ensure 保证还有 h 高度的空间，不够就分页。
// 若当前就在页首（刚分过页）则不再分页，避免空页 / 死循环。
func (r *renderer) ensure(h float64) {
	if r.y+h <= r.bottom {
		return
	}
	if r.y <= r.top+0.01 {
		return
	}
	r.pageBreak()
}

// pageBreak 新起一页，并把引用竖线在新旧两页上分别收尾 / 续起。
func (r *renderer) pageBreak() {
	for _, b := range r.bars {
		r.vline(b.x, b.y0, r.bottom, colQuoteBar, 0.4)
	}
	r.pdf.AddPage()
	r.page++
	r.y = r.top
	r.curSize = -1 // AddPage 之后字体状态由页脚改写过，缓存作废
	for _, b := range r.bars {
		b.y0 = r.top
	}
}

// drawFooter 页脚：居中「第 X / Y 页」。Y 由 fpdf 在输出时替换占位符得到。
func (r *renderer) drawFooter() {
	d := r.pdf
	x, y := d.GetXY()
	d.SetFont(fontFamily, "", 8.5)
	d.SetTextColor(colMute.r, colMute.g, colMute.b)
	d.SetXY(marginLeft, footerY)
	d.CellFormat(pageWidth-marginLeft-marginRight, 5, fmt.Sprintf("第 %d / %s 页", d.PageNo(), pageAlias), "", 0, "C", false, 0, "")
	d.SetTextColor(colText.r, colText.g, colText.b)
	d.SetXY(x, y)
	r.curSize = -1
}

// useFont 切换字体（相同的样式 / 字号不重复下发指令）。
func (r *renderer) useFont(style string, size float64) {
	if r.curStyle == style && r.curSize == size {
		return
	}
	r.pdf.SetFont(fontFamily, style, size)
	r.curStyle, r.curSize = style, size
}

func (r *renderer) setText(c rgb) { r.pdf.SetTextColor(c.r, c.g, c.b) }
func (r *renderer) setFill(c rgb) { r.pdf.SetFillColor(c.r, c.g, c.b) }
func (r *renderer) setDraw(c rgb) { r.pdf.SetDrawColor(c.r, c.g, c.b) }

// hline 画一条水平线。
func (r *renderer) hline(x0, x1, y float64, c rgb, lw float64) {
	r.setDraw(c)
	r.pdf.SetLineWidth(lw)
	r.pdf.Line(x0, y, x1, y)
	r.noteBottom(y)
}

// vline 画一条竖线。
func (r *renderer) vline(x, y0, y1 float64, c rgb, lw float64) {
	r.setDraw(c)
	r.pdf.SetLineWidth(lw)
	r.pdf.Line(x, y0, x, y1)
	if y0 < y1 {
		r.noteBottom(y1)
	} else {
		r.noteBottom(y0)
	}
}

// fillRect 填充矩形。
func (r *renderer) fillRect(x, y, w, h float64, c rgb) {
	if w <= 0 || h <= 0 {
		return
	}
	r.setFill(c)
	r.pdf.Rect(x, y, w, h, "F")
	r.noteBottom(y + h)
}

// strokeRect 描边矩形（可选填充）。
func (r *renderer) strokeRect(x, y, w, h float64, fill *rgb, line rgb, lw float64) {
	if w <= 0 || h <= 0 {
		return
	}
	style := "D"
	if fill != nil {
		r.setFill(*fill)
		style = "FD"
	}
	r.setDraw(line)
	r.pdf.SetLineWidth(lw)
	r.pdf.Rect(x, y, w, h, style)
	r.noteBottom(y + h)
}

// gapAfter 段后间距（按正文字号的比例）。紧凑列表项里收紧到很小的值。
func (r *renderer) gapAfter(size float64) {
	if r.tight > 0 {
		r.y += pt2mm(size * 0.25)
		return
	}
	r.y += pt2mm(size * 0.85)
}

// textWidth 量一段文字的宽度（mm）。空串返回 0。
// 量宽前先过滤非 BMP 字符：fpdf 记账用到的 rune 时遇到 r > 0xFFFF 会越界 panic。
func (r *renderer) textWidth(s, style string, size float64) float64 {
	s = sanitizeText(s)
	if s == "" {
		return 0
	}
	r.useFont(style, size)
	return r.pdf.GetStringWidth(s)
}
