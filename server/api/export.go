package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/tt22yui/zfook/pdf"
	"github.com/tt22yui/zfook/store"
)

// maxExportBodyBytes 导出请求体上限（正文字节数），与保存笔记一致。
const maxExportBodyBytes = 8 << 20

// exportPDFReq 导出 PDF 的请求体。Title 可选：笔记独立标题，空时按正文首行回退。
type exportPDFReq struct {
	Title   string `json:"title"`
	Content string `json:"content"`
}

// exportPDF 把 Markdown 正文在后台渲染成 PDF，直接以附件流返回（前端拿到后触发下载）。
func (h *handler) exportPDF(w http.ResponseWriter, r *http.Request) {
	var req exportPDFReq
	if err := readJSON(r, maxExportBodyBytes, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeErr(w, http.StatusBadRequest, "empty_note", "空笔记无法导出 PDF")
		return
	}
	data, err := pdf.Render(req.Content, pdf.Options{AttachmentsRoot: h.s.AttachmentsRoot()})
	if err != nil {
		if errors.Is(err, pdf.ErrEmptyContent) {
			writeErr(w, http.StatusBadRequest, "empty_note", "空笔记无法导出 PDF")
			return
		}
		writeErr(w, http.StatusInternalServerError, "pdf_failed", "PDF 生成失败："+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", pdfContentDisposition(exportFileNameFor(req.Title, req.Content)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// exportFileNameFor 导出文件名：优先用笔记独立标题，标题为空时按正文首行前 30 字符回退；
// 清洗掉非法文件名字符后加 .pdf。
func exportFileNameFor(title, content string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		t = store.DeriveTitle(content)
	}
	return sanitizeFileName(t) + ".pdf"
}

// exportFileName 旧入口（只有正文时按正文首行回退），测试与兼容调用使用。
func exportFileName(content string) string {
	return exportFileNameFor("", content)
}

// sanitizeFileName 与前端 safeFileName 保持一致：
// Windows / Unix 都不允许的 \ / : * ? " < > | 与控制字符换成空格，合并空白并 trim，空则回退「无标题」。
func sanitizeFileName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, c := range name {
		switch {
		case c < 0x20 || c == 0x7f:
			b.WriteRune(' ')
		case strings.ContainsRune(`\/:*?"<>|`, c):
			b.WriteRune(' ')
		default:
			b.WriteRune(c)
		}
	}
	cleaned := strings.Join(strings.Fields(b.String()), " ")
	if cleaned == "" {
		return "无标题"
	}
	return cleaned
}

// pdfContentDisposition 生成下载响应头：ASCII 兜底名 + RFC 5987 的 UTF-8 真名（中文标题）。
func pdfContentDisposition(filename string) string {
	return fmt.Sprintf("attachment; filename=\"note.pdf\"; filename*=UTF-8''%s", encodeRFC5987(filename))
}

// encodeRFC5987 按 RFC 5987 的 attr-char 集合做百分号编码（其余字节一律 %XX）。
func encodeRFC5987(s string) string {
	const attrChars = "!#$&+-.^_`|~"
	var b strings.Builder
	b.Grow(len(s) * 3)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			b.WriteByte(c)
		case strings.IndexByte(attrChars, c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteString(fmt.Sprintf("%%%02X", c))
		}
	}
	return b.String()
}
