package pdf

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	extensionast "github.com/yuin/goldmark/extension/ast"
)

/* ---------------- 块级分发 ---------------- */

// renderBlocks 依次渲染 parent 的所有子块。
func (r *renderer) renderBlocks(parent ast.Node, depth int) {
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		r.renderBlock(c, depth)
	}
}

// renderBlock 按节点类型分发到具体块级渲染器；未知节点下钻，尽量不丢内容。
func (r *renderer) renderBlock(n ast.Node, depth int) {
	if depth > maxBlockDepth {
		return
	}
	switch n.Kind() {
	case ast.KindHeading:
		if h, ok := n.(*ast.Heading); ok {
			r.renderHeading(h)
		}
	case ast.KindParagraph, ast.KindTextBlock:
		r.renderParagraph(n)
	case ast.KindBlockquote:
		r.renderBlockquote(n, depth)
	case ast.KindList:
		if l, ok := n.(*ast.List); ok {
			r.renderList(l, depth)
		}
	case ast.KindFencedCodeBlock, ast.KindCodeBlock, ast.KindHTMLBlock:
		r.renderCodeBlock(n)
	case ast.KindThematicBreak:
		r.renderRule()
	case ast.KindLinkReferenceDefinition:
		// 链接引用定义本身不显示
	case ast.KindListItem:
		// 孤儿列表项（理论上不会出现）：按普通容器渲染
		r.renderBlocks(n, depth+1)
	default:
		if n.Kind() == extensionast.KindTable {
			if t, ok := n.(*extensionast.Table); ok {
				r.renderTable(t)
			}
			return
		}
		r.renderBlocks(n, depth+1)
	}
}

/* ---------------- 标题 ---------------- */

// headingSize 各级标题字号（pt）。
func headingSize(level int) float64 {
	switch level {
	case 1:
		return 22
	case 2:
		return 18
	case 3:
		return 15
	case 4:
		return 13
	case 5:
		return 12
	default:
		return bodySize
	}
}

// renderHeading 渲染 1~6 级标题（粗体，h4 往下用深灰）。
func (r *renderer) renderHeading(h *ast.Heading) {
	level := h.Level
	if level < 1 {
		level = 1
	}
	if level > 6 {
		level = 6
	}
	spans := r.collectSpans(h)
	if len(spans) == 0 {
		return
	}
	for i := range spans {
		spans[i].flags |= flagBold
	}
	size := headingSize(level)
	lh := pt2mm(size * 1.35)
	// 段前留白（页面顶部不留）
	if r.y > r.top+1.0 {
		r.y += pt2mm(size * 1.0)
	}
	// 别把标题孤零零留在页尾：至少再留出一行正文的高度
	r.ensure(lh + pt2mm(bodySize*bodyRatio))
	lines := r.wrapTokens(buildTokens(spans), size, r.width())
	if len(lines) == 0 {
		return
	}
	var color *rgb
	if level >= 4 {
		dim := colDim
		color = &dim
	}
	r.drawLines(lines, lineOpts{base: size, lh: lh, x: r.left, width: r.width(), align: "L", color: color})
	r.y += pt2mm(size * 0.4)
}

/* ---------------- 段落 ---------------- */

// renderParagraph 渲染段落 / 紧凑列表项里的文本块。
func (r *renderer) renderParagraph(n ast.Node) {
	// 独占一段的图片按块级处理（避免图片被当成行内文字排在一行里）
	if alt, dest, ok := r.imageOnly(n); ok {
		r.renderImageBlock(alt, dest)
		return
	}
	spans := r.collectSpans(n)
	if len(spans) == 0 {
		return
	}
	lines := r.wrapTokens(buildTokens(spans), bodySize, r.width())
	if len(lines) == 0 {
		return
	}
	r.drawLines(lines, lineOpts{
		base:      bodySize,
		lh:        pt2mm(bodySize * bodyRatio),
		x:         r.left,
		width:     r.width(),
		align:     "L",
		inlineBox: true,
	})
	r.gapAfter(bodySize)
}

// imageOnly 判断块里是否只有一张图片（其余都是空白文字）。
func (r *renderer) imageOnly(n ast.Node) (alt, dest string, ok bool) {
	var img *ast.Image
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch t := c.(type) {
		case *ast.Image:
			if img != nil {
				return "", "", false
			}
			img = t
		case *ast.Text:
			if len(bytes.TrimSpace(t.Segment.Value(r.src))) != 0 {
				return "", "", false
			}
		default:
			return "", "", false
		}
	}
	if img == nil {
		return "", "", false
	}
	return altOf(img, r.src), string(img.Destination), true
}

/* ---------------- 列表 ---------------- */

// renderList 渲染有序 / 无序列表（支持嵌套，按层缩进）。
func (r *renderer) renderList(l *ast.List, depth int) {
	indent := 6.0 // 每层列表缩进（mm）
	num := l.Start
	if num <= 0 {
		num = 1
	}
	tight := 0
	if l.IsTight {
		tight = 1
	}
	for c := l.FirstChild(); c != nil; c = c.NextSibling() {
		if c.Kind() != ast.KindListItem {
			continue
		}
		marker := "•"
		if l.IsOrdered() {
			marker = strconv.Itoa(num) + "."
			num++
		}
		r.renderListItem(c, marker, indent, depth, tight)
	}
}

// taskCheckBoxOf 判断列表项是不是任务列表项（首段第一个行内节点是 TaskCheckBox）。
func taskCheckBoxOf(item ast.Node) (*extensionast.TaskCheckBox, bool) {
	first := item.FirstChild()
	if first == nil {
		return nil, false
	}
	for c := first.FirstChild(); c != nil; c = c.NextSibling() {
		if cb, ok := c.(*extensionast.TaskCheckBox); ok {
			return cb, true
		}
	}
	return nil, false
}

// drawTaskCheckBox 在列表标记栏画一个任务复选框：未勾选空心方框；已勾选方框 + 对勾。
// 不依赖字体是否收录 ☐ / ☑，因此内嵌 Noto Sans SC 子集也能正常显示。
func (r *renderer) drawTaskCheckBox(x, y, boxW, lh float64, checked bool) {
	const box = 3.0
	bx := x + boxW - box
	by := y + (lh-box)/2
	var fill *rgb
	line := colDim
	lw := 0.3
	if checked {
		f := colTableHdr
		fill = &f
		line = colAccent
		lw = 0.35
	}
	r.strokeRect(bx, by, box, box, fill, line, lw)
	if !checked {
		return
	}
	// 对勾：两段折线（短笔画 + 长笔画），落在方框中部
	r.setDraw(colAccent)
	r.pdf.SetLineWidth(0.45)
	r.pdf.Line(bx+0.65, by+1.55, bx+1.35, by+2.25)
	r.pdf.Line(bx+1.35, by+2.25, bx+2.45, by+0.85)
	r.noteBottom(by + box)
}

// renderListItem 先画列表标记（右对齐到缩进栏位），再按缩进渲染条目内容。
// 任务列表项用绘制的复选框代替项目符号 / 编号。
func (r *renderer) renderListItem(item ast.Node, marker string, indent float64, depth, tight int) {
	lh := pt2mm(bodySize * bodyRatio)
	r.ensure(lh)
	markerW := indent - 2.4
	if markerW < 3 {
		markerW = 3
	}
	if cb, ok := taskCheckBoxOf(item); ok {
		r.drawTaskCheckBox(r.left, r.y, markerW, lh, cb.IsChecked)
	} else {
		r.useFont("", bodySize)
		r.setText(r.spanColor(0, nil))
		r.pdf.SetXY(r.left, r.y)
		r.pdf.CellFormat(markerW, lh, marker, "", 0, "R", false, 0, "")
	}

	oldLeft := r.left
	r.left += indent
	if tight > 0 {
		r.tight++
	}
	before := r.y
	r.renderBlocks(item, depth+1)
	// 空条目：也要占一行，否则下一个标记会叠上来
	if r.y <= before+0.001 {
		r.y = before + lh
	}
	if tight > 0 {
		r.tight--
	}
	r.left = oldLeft
}

/* ---------------- 引用 ---------------- */

// renderBlockquote 渲染引用：左侧竖线 + 缩进 + 灰色文字（支持嵌套与跨页）。
func (r *renderer) renderBlockquote(n ast.Node, depth int) {
	bar := &quoteBar{x: r.left + 1.0, y0: r.y}
	r.bars = append(r.bars, bar)
	oldLeft := r.left
	r.left += 5.0
	r.gray++
	r.renderBlocks(n, depth+1)
	r.gray--
	r.left = oldLeft
	// 收尾：竖线补画到当前游标（跨页的部分已在 pageBreak 里画过）
	r.bars = r.bars[:len(r.bars)-1]
	if r.y > bar.y0 {
		r.vline(bar.x, bar.y0, r.y, colQuoteBar, 0.4)
	}
}

/* ---------------- 代码块 ---------------- */

// renderCodeBlock 渲染围栏 / 缩进代码块（以及原样 HTML 块）：
// 浅灰底 + 细边框 + 小字号，长行折行，可跨页。
func (r *renderer) renderCodeBlock(n ast.Node) {
	size := codeSize
	lh := pt2mm(size * 1.6)
	padH := 3.0
	padV := 2.0

	rows := make([]string, 0, 16)
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		rows = append(rows, strings.TrimRight(string(seg.Value(r.src)), "\r\n"))
	}
	for len(rows) > 0 && strings.TrimSpace(rows[len(rows)-1]) == "" {
		rows = rows[:len(rows)-1]
	}
	if len(rows) == 0 {
		rows = []string{""}
	}

	x0 := r.left
	w := r.width()
	inner := w - 2*padH
	if inner < 8 {
		inner = 8
	}
	if r.y > r.top+1.0 {
		r.y += 1.5
	}
	r.ensure(lh + 2*padV)
	topY := r.y
	topPage := r.page
	// 顶部内边距
	r.codeRowBg(x0, w, padV)
	r.y += padV
	for _, row := range rows {
		// 代码块不做 emoji 贴图（保持原有行为：非 BMP 字符按文字通道丢掉）
		wrapped := r.wrapTokens(buildTokensWith([]span{{text: row}}, false), size, inner)
		if len(wrapped) == 0 {
			wrapped = [][]lineSpan{{}}
		}
		for _, ln := range wrapped {
			r.ensure(lh)
			r.codeRowBg(x0, w, lh)
			r.drawLineInBox(ln, x0+padH, r.y, inner, lineOpts{base: size, lh: lh, x: x0 + padH, width: inner, align: "L"})
			r.y += lh
		}
	}
	// 底部内边距
	r.codeRowBg(x0, w, padV)
	r.y += padV
	// 上下横线（顶线只在没跨页时补，跨页后由底色接续看起来是连续块）
	if r.page == topPage {
		r.hline(x0, x0+w, topY, colBorder, 0.2)
	}
	r.hline(x0, x0+w, r.y, colBorder, 0.2)
	r.gapAfter(bodySize)
}

// codeRowBg 铺一行代码块的底色与左右边框（行高由调用方给出，游标不动）。
func (r *renderer) codeRowBg(x, w, h float64) {
	if h <= 0 {
		return
	}
	r.fillRect(x, r.y, w, h, colPanel2)
	r.vline(x, r.y, r.y+h, colBorder, 0.2)
	r.vline(x+w, r.y, r.y+h, colBorder, 0.2)
}

/* ---------------- 表格 ---------------- */

// tableCellData 一个单元格的待排版内容。
type tableCellData struct {
	spans []span
	align string
}

// renderTable 渲染 GFM 表格：表头浅灰底粗体、细边框、单元格内自动换行、行不跨页。
func (r *renderer) renderTable(t *extensionast.Table) {
	type srcRow struct {
		cells []tableCellData
		head  bool
	}
	src := make([]srcRow, 0, 8)
	for c := t.FirstChild(); c != nil; c = c.NextSibling() {
		head := c.Kind() == extensionast.KindTableHeader
		if !head && c.Kind() != extensionast.KindTableRow {
			continue
		}
		cells := make([]tableCellData, 0, 6)
		idx := 0
		for cc := c.FirstChild(); cc != nil; cc = cc.NextSibling() {
			if cc.Kind() != extensionast.KindTableCell {
				continue
			}
			align := "L"
			if cell, ok := cc.(*extensionast.TableCell); ok {
				switch cell.Alignment {
				case extensionast.AlignCenter:
					align = "C"
				case extensionast.AlignRight:
					align = "R"
				}
			}
			cells = append(cells, tableCellData{spans: r.collectSpans(cc), align: align})
			idx++
		}
		if len(cells) == 0 {
			continue
		}
		src = append(src, srcRow{cells: cells, head: head})
	}
	if len(src) == 0 {
		return
	}
	ncols := 0
	for _, rw := range src {
		if len(rw.cells) > ncols {
			ncols = len(rw.cells)
		}
	}
	if ncols == 0 {
		return
	}

	// 列宽：先按每列最宽的内容算理想宽度，再压 / 撑到版心宽度
	natural := make([]float64, ncols)
	for _, rw := range src {
		for j := 0; j < ncols && j < len(rw.cells); j++ {
			w := 0.0
			for _, sp := range rw.cells[j].spans {
				if sp.text == "" {
					continue
				}
				flags := sp.flags
				if rw.head {
					flags |= flagBold
				}
				style, size := r.spanFont(flags, cellSize)
				w += r.textWidth(sp.text, style, size)
			}
			if w > natural[j] {
				natural[j] = w
			}
		}
	}
	// 列宽 + 单元格内边距 / 字号（列极多时自动收窄内边距并缩小字号，保证不越框）
	lay := r.tableCellWidths(natural)
	padV := tablePadV
	cellLH := pt2mm(lay.fontSize * 1.55)

	// 预排每个单元格的行，并算出每行高度（行内取最高的一格）
	type laidCell struct {
		lines [][]lineSpan
		align string
	}
	type laidRow struct {
		cells  []laidCell
		head   bool
		height float64
		lines  int // 该行最高单元格占几行（超高行按行边界切片跨页）
	}
	laid := make([]laidRow, 0, len(src))
	for _, rw := range src {
		lr := laidRow{head: rw.head, lines: 1}
		maxLines := 1
		for j := 0; j < ncols; j++ {
			var spans []span
			align := "L"
			if j < len(rw.cells) {
				spans = rw.cells[j].spans
				align = rw.cells[j].align
			}
			if rw.head {
				for k := range spans {
					spans[k].flags |= flagBold
				}
			}
			lns := r.wrapTokens(buildTokens(spans), lay.fontSize, lay.inner[j])
			if len(lns) > maxLines {
				maxLines = len(lns)
			}
			lr.cells = append(lr.cells, laidCell{lines: lns, align: align})
		}
		lr.lines = maxLines
		lr.height = float64(maxLines)*cellLH + 2*padV
		laid = append(laid, lr)
	}

	if r.y > r.top+1.0 {
		r.y += 1.5
	}
	// drawRowSlice 画一行的第 [from, to) 行文本（底色 + 边框 + 单元格文字），高度由调用方给出。
	drawRowSlice := func(lr laidRow, from, to int, height float64) {
		x := r.left
		for j := 0; j < ncols; j++ {
			cw := lay.widths[j]
			var fill *rgb
			if lr.head {
				hdr := colTableHdr
				fill = &hdr
			}
			r.strokeRect(x, r.y, cw, height, fill, colRule, 0.2)
			inner := lay.inner[j]
			o := lineOpts{base: lay.fontSize, lh: cellLH, x: x + lay.padH, width: inner, align: lr.cells[j].align}
			ay := r.y + padV
			for _, ln := range sliceLines(lr.cells[j].lines, from, to) {
				r.drawLineInBox(ln, x+lay.padH, ay, inner, o)
				ay += cellLH
			}
			x += cw
		}
		r.y += height
		r.noteBottom(r.y)
	}
	// 整行整行地画（= 取整行的全部文本行）
	drawRow := func(lr laidRow) { drawRowSlice(lr, 0, lr.lines, lr.height) }

	// 表头行下标：换页续排时补画一次表头，读起来不至于失去列含义
	headIdx := -1
	for i := range laid {
		if laid[i].head {
			headIdx = i
			break
		}
	}
	// repeatHeader 换页后补画表头：剩余空间不够（表头 + need）就不画，别把内容挤掉
	repeatHeader := func(rowIdx int, need float64) {
		if headIdx < 0 || headIdx == rowIdx {
			return
		}
		if h := laid[headIdx]; r.y+h.height+need <= r.bottom {
			drawRow(h)
		}
	}

	pageH := r.bottom - r.top // 一页正文区的可用高度
	curPage := r.page
	for i, lr := range laid {
		if lr.height <= pageH {
			// 普通行：一行不跨页截断，当前页放不下就整行挪到下一页
			r.ensure(lr.height)
			if r.page != curPage {
				curPage = r.page
				repeatHeader(i, lr.height)
			}
			drawRow(lr)
			continue
		}
		// 超高行（单行高度超过一页）：原子硬画会溢出页底、压住页脚还丢内容，
		// 所以按行边界切片，一片一片往下排，每片各自画边框与底纹。
		for from := 0; from < lr.lines; {
			to := r.rowChunkEnd(from, lr.lines, cellLH, padV)
			if to <= from {
				// 当前页已放不下一行：换页后再继续
				r.pageBreak()
				curPage = r.page
				repeatHeader(i, cellLH+2*padV)
				continue
			}
			drawRowSlice(lr, from, to, float64(to-from)*cellLH+2*padV)
			from = to
			if from < lr.lines {
				r.pageBreak()
				curPage = r.page
				repeatHeader(i, cellLH+2*padV)
			}
		}
	}
	r.gapAfter(bodySize)
}

// rowChunkEnd 返回当前页最多能把该表格行画到第几行（切片右端，开区间）。
// 返回值 <= from 表示当前页已经放不下一行，调用方需要先换页；
// 页首仍放不下时强制推进一行，避免「换页 → 还放不下」的死循环。
func (r *renderer) rowChunkEnd(from, total int, cellLH, padV float64) int {
	if from >= total {
		return total
	}
	fit := int((r.bottom - r.y - 2*padV) / cellLH)
	if fit < 1 {
		if r.y <= r.top+0.01 {
			fit = 1
		} else {
			return from
		}
	}
	if n := total - from; n < fit {
		fit = n
	}
	return from + fit
}

// sliceLines 取一个单元格的第 [from, to) 行；单元格行数比别的格少时，越界部分按空处理。
func sliceLines(lines [][]lineSpan, from, to int) [][]lineSpan {
	if from < 0 {
		from = 0
	}
	if to > len(lines) {
		to = len(lines)
	}
	if from >= to {
		return nil
	}
	return lines[from:to]
}

// 表格排版常量（mm）。
const (
	tablePadH    = 1.8 // 单元格左右内边距
	tablePadV    = 1.4 // 单元格上下内边距
	tableMinPadH = 0.5 // 列特别多时允许收窄到的最小内边距
	tableMinColW = 9.0 // 常规列数下的最小列宽
)

// cellMinInner 单元格内可用文字宽度的下限（mm）：列极多时列宽可能比内边距还小，
// 这里只保证一个很小的正值（内边距与字号已在 tableCellWidths 里提前收敛过）。
const cellMinInner = 0.3

// cellInner 单元格内可用文字宽度（列宽减去左右内边距），永不超过列宽本身。
func cellInner(colW, padH float64) float64 {
	inner := colW - 2*padH
	if inner < cellMinInner {
		inner = cellMinInner
	}
	if inner > colW {
		inner = colW
	}
	return inner
}

// tableCellLayout 表格单元格排版度量：列宽、左右内边距、单元格字号与每列可用文字宽。
type tableCellLayout struct {
	widths   []float64
	padH     float64
	fontSize float64
	inner    []float64
}

// tableCellWidths 按各列理想宽算列宽，并推出单元格的内边距与字号。
//
// 常规列数（4~14 列）下内边距 1.8mm、字号 10.5pt 保持不变；
// 列多到一列放不下一个汉字时，先收窄内边距，再按比例缩小字号（缩到 0.05pt 为止），
// 这样每个单元格至少能排下一行字，且文字永远不会越出单元格右边框、不会越过版心。
func (r *renderer) tableCellWidths(natural []float64) tableCellLayout {
	ncols := len(natural)
	lay := tableCellLayout{
		widths:   distributeWidths(natural, r.width(), tablePadH, tableMinColW),
		padH:     tablePadH,
		fontSize: cellSize,
	}
	if ncols == 0 {
		return lay
	}
	minCol := lay.widths[0]
	for _, w := range lay.widths[1:] {
		if w < minCol {
			minCol = w
		}
	}
	charW := r.textWidth("中", "", cellSize)
	if charW > 0 {
		if minCol-2*lay.padH < charW {
			lay.padH = tableMinPadH
		}
		if avail := minCol - 2*lay.padH; avail < charW {
			if avail > cellMinInner {
				lay.fontSize = cellSize * avail / charW
			} else {
				// 内边距已是下限还放不下：内边距归零，字号按列宽等比缩小
				lay.padH = 0
				lay.fontSize = cellSize * minCol / charW
			}
			if lay.fontSize < 0.05 {
				lay.fontSize = 0.05
			}
		}
	}
	lay.inner = make([]float64, ncols)
	for j, w := range lay.widths {
		lay.inner[j] = cellInner(w, lay.padH)
	}
	return lay
}

// distributeWidths 把各列的「理想宽度」（内容宽 + 左右内边距）摊到 avail 总宽上：
// 富余时按比例撑满版心，不足时按各列可压缩空间等比压缩，每列不低于 minW。
func distributeWidths(content []float64, avail, pad, minW float64) []float64 {
	n := len(content)
	out := make([]float64, n)
	if n == 0 {
		return out
	}
	ideal := make([]float64, n)
	total := 0.0
	for i, c := range content {
		if c < 0 {
			c = 0
		}
		v := c + 2*pad
		if v < minW {
			v = minW
		}
		ideal[i] = v
		total += v
	}
	if total <= 0 {
		for i := range out {
			out[i] = avail / float64(n)
		}
		return out
	}
	if total <= avail {
		k := avail / total
		for i := range out {
			out[i] = ideal[i] * k
		}
		return out
	}
	slack := make([]float64, n)
	totalSlack := 0.0
	for i := range ideal {
		s := ideal[i] - minW
		if s < 0 {
			s = 0
		}
		slack[i] = s
		totalSlack += s
	}
	if totalSlack <= 0 {
		for i := range out {
			out[i] = avail / float64(n)
		}
		return out
	}
	excess := total - avail
	if excess > totalSlack {
		excess = totalSlack
	}
	for i := range out {
		out[i] = ideal[i] - excess*slack[i]/totalSlack
	}
	// 兜底：数值误差或所有列已压到 minW 时整体等比收缩，保证不超版心
	sum := 0.0
	for _, v := range out {
		sum += v
	}
	if sum > avail+0.001 {
		k := avail / sum
		for i := range out {
			out[i] *= k
		}
	}
	return out
}

/* ---------------- 分隔线 ---------------- */

// renderRule 渲染分隔线。
func (r *renderer) renderRule() {
	r.y += 3.0
	r.ensure(2.0)
	r.hline(r.left, r.right, r.y, colRule, 0.25)
	r.y += 5.0
}
