package pdf

import (
	"bytes"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-pdf/fpdf"
	"github.com/yuin/goldmark/ast"
	"golang.org/x/image/webp"
)

// maxImageBytes 单张图片的体积上限（超过就渲染成占位文字，避免把 PDF 撑爆）。
const maxImageBytes = 20 << 20

// altOf 取图片节点的 alt 纯文字（去掉换行 / 多余空白）。
func altOf(t *ast.Image, src []byte) string {
	alt := strings.Join(strings.Fields(string(t.Text(src))), " ")
	alt = strings.Trim(alt, "[]")
	return alt
}

// imagePlaceholderLabel 图片占位文字，例如 [图片：架构图]。
func imagePlaceholderLabel(alt string) string {
	if alt == "" {
		return "[图片]"
	}
	return "[图片：" + alt + "]"
}

// renderImageBlock 渲染独占一段的图片。
// 外链图片、data URI、缺失文件、fpdf 不支持的格式一律降级成占位文字（不联网）。
func (r *renderer) renderImageBlock(alt, dest string) {
	tp, data, ok := r.loadAttachment(dest)
	if !ok || !imageUsable(tp, data) {
		r.renderPlaceholder(alt)
		return
	}
	r.imgSeq++
	name := "img" + strconv.Itoa(r.imgSeq)
	info := r.pdf.RegisterImageOptionsReader(name, fpdf.ImageOptions{ImageType: tp}, bytes.NewReader(data))
	if info == nil || r.pdf.Error() != nil {
		r.renderPlaceholder(alt)
		return
	}
	pxW, pxH := info.Width(), info.Height()
	if pxW <= 0 || pxH <= 0 {
		r.renderPlaceholder(alt)
		return
	}
	// 等比缩放到版心宽度内；高度再按页面可用高度（70%）兜一次
	maxW := r.width()
	maxH := (r.bottom - r.top) * 0.7
	w := maxW
	h := w * pxH / pxW
	if h > maxH {
		h = maxH
		w = h * pxW / pxH
	}
	// 别让图片被分页切断：放不下就整张挪到下一页
	if r.y+h > r.bottom {
		r.pageBreak()
	}
	r.pdf.ImageOptions(name, r.left, r.y, w, h, false, fpdf.ImageOptions{ImageType: tp}, 0, "")
	r.y += h
	r.gapAfter(bodySize)
}

// renderPlaceholder 画一个浅底细边框的占位框，里面是 [图片：alt]。
func (r *renderer) renderPlaceholder(alt string) {
	fs := bodySize * 0.9
	label := imagePlaceholderLabel(alt)
	boxW := r.textWidth(label, "", fs) + 8.0
	if boxW > r.width() {
		boxW = r.width()
	}
	inner := boxW - 6.0
	if inner < 8 {
		inner = 8
	}
	lines := r.wrapTokens(buildTokens([]span{{text: label, flags: flagMuted}}), fs, inner)
	if len(lines) == 0 {
		return
	}
	lineH := pt2mm(fs * 1.55)
	padV := 1.6
	boxH := float64(len(lines))*lineH + 2*padV
	if r.y+boxH+1.0 > r.bottom {
		r.pageBreak()
	}
	r.y += 1.0
	fill := colPanel2
	r.strokeRect(r.left, r.y, boxW, boxH, &fill, colBorder, 0.2)
	o := lineOpts{base: fs, lh: lineH, x: r.left, width: boxW, align: "C"}
	ay := r.y + padV
	for _, ln := range lines {
		r.drawLineInBox(ln, r.left, ay, boxW, o)
		ay += lineH
	}
	r.y += boxH
	r.gapAfter(bodySize)
}

// loadAttachment 只从附件目录读本地图片：
// 仅接受 /attachments/<name>，做路径穿越校验，限制扩展名与体积。
//
// 返回的 tp 是 fpdf 的图片类型（PNG / JPG / GIF）；不支持的格式返回 false。
func (r *renderer) loadAttachment(dest string) (tp string, data []byte, ok bool) {
	root := strings.TrimSpace(r.opts.AttachmentsRoot)
	if root == "" {
		return "", nil, false
	}
	raw := strings.TrimSpace(dest)
	if raw == "" {
		return "", nil, false
	}
	// 外链 / data URI 一律不抓（PDF 生成不联网）
	if strings.Contains(raw, "://") || strings.HasPrefix(raw, "//") || strings.HasPrefix(strings.ToLower(raw), "data:") {
		return "", nil, false
	}
	// 去掉查询串与锚点，只按路径解析
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	p := strings.TrimPrefix(raw, "/")
	const prefix = "attachments/"
	if !strings.HasPrefix(p, prefix) {
		return "", nil, false
	}
	name := strings.TrimPrefix(p, prefix)
	if dec, err := url.PathUnescape(name); err == nil {
		name = dec
	}
	if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, "\\\x00") {
		return "", nil, false
	}
	tp = imageTypeOf(name)
	if tp == "" && !strings.EqualFold(filepath.Ext(name), ".webp") {
		return "", nil, false
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", nil, false
	}
	full := filepath.Join(root, clean)
	// 再确认一次：解析后必须仍在附件目录内
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", nil, false
	}
	st, err := os.Stat(full)
	if err != nil || st.IsDir() || st.Size() == 0 || st.Size() > maxImageBytes {
		return "", nil, false
	}
	data, err = os.ReadFile(full)
	if err != nil {
		return "", nil, false
	}
	// 扩展名与实际内容不符时以内容为准（内容也认不出来就交给下面的可用性检查）
	if sniff := sniffImageType(data); sniff != "" {
		tp = sniff
		return tp, data, true
	}
	// WebP：fpdf 不能直接注册，先解码再转成 PNG（保证含 WebP 图片的笔记导出 PDF 时也能带上图）
	if isWebP(data) {
		if pngData, ok := transcodeWebP(data); ok {
			return "PNG", pngData, true
		}
		return "", nil, false
	}
	if tp == "" {
		return "", nil, false
	}
	return tp, data, true
}

// isWebP 按文件头判断是否是 WebP（RIFF....WEBP）。
func isWebP(data []byte) bool {
	return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
}

// transcodeWebP 把 WebP 解码后无损转成 PNG，交给 fpdf 注册。
func transcodeWebP(data []byte) ([]byte, bool) {
	img, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

// imageTypeOf 按扩展名判断图片类型；不支持的格式返回空串。
func imageTypeOf(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "PNG"
	case ".jpg", ".jpeg":
		return "JPG"
	case ".gif":
		return "GIF"
	}
	return ""
}

// sniffImageType 按文件头判断图片类型。
func sniffImageType(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "PNG"
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "JPG"
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return "GIF"
	}
	return ""
}

// imageUsable 用一份一次性文档试注册图片，确认 fpdf 能解析它。
// fpdf 的错误是粘性的（出错后整份文档都失败），所以不能拿主文档去试错。
func imageUsable(tp string, data []byte) bool {
	if tp == "" || len(data) == 0 {
		return false
	}
	probe := fpdf.New("P", "mm", "A4", "")
	probe.RegisterImageOptionsReader("probe", fpdf.ImageOptions{ImageType: tp}, bytes.NewReader(data))
	return probe.Error() == nil
}
