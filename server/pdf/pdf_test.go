package pdf

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sampleNote 覆盖所有主要排版元素的验收样例（标题 / 粗体 / 列表 / 引用 / 代码 / 表格 / 链接 / 分隔线 / 图片）。
const sampleNote = `# 项目复盘 · 2026

这是一段**中文正文**，混排 **bold words**、*斜体*、` + "`inline code`" + `、[一个链接](https://example.com/doc) 与 ~~删除线~~，
还有 #标签 与行内换行。

## 二级标题

### 三级标题

#### 四级标题

##### 五级标题

正文第二段，用来验证段落间距与自动换行：中文按字符折行，English words break at spaces，
超长英文词 supercalifragilisticexpialidocious-and-even-longer 也不会溢出右边距。

- 无序列表第一项
- 无序列表第二项，带 **加粗** 与 ` + "`code`" + `
  - 嵌套一层
    - 再嵌套一层
- 第三项

1. 有序列表第一项
2. 有序列表第二项
3. 有序列表第三项

> 引用第一段：灰色文字 + 左侧竖线。
>
> > 嵌套引用，验证第二层缩进。
>
> - 引用里的列表项
> - 第二项

` + "```go" + `
func main() {
    // 代码块：浅灰底 + 细边框 + 小字号
    fmt.Println("超长的一行代码用来验证折行是否会超出右边距：", "it's a very very long line with many words inside the fenced code block")
}
` + "```" + `

| 名称 | 说明 | 数量 |
| --- | :---: | ---: |
| 降维打击 | 一句话说清楚这件事 | 12 |
| 项目复盘 | 单元格内的自动换行，这一格特意写得很长很长很长很长很长很长 | 3 |

---

![本地图片](/attachments/table.png)

![缺失图片](/attachments/not-found.png)

![外链图片](https://example.com/remote.png)
`

// writeTestPNG 在附件目录里放一张 400x220 的图，返回附件根目录（即 <data>/attachments）。
func writeTestPNG(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "attachments")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir attachments: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 400, 220))
	for y := 0; y < 220; y++ {
		for x := 0; x < 400; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 160, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	return dir
}

// countPages 数 PDF 里的页面对象个数（/Type /Page，排除 /Type /Pages）。
func countPages(data []byte) int {
	n := bytes.Count(data, []byte("/Type /Page"))
	n -= bytes.Count(data, []byte("/Type /Pages"))
	if n < 0 {
		n = 0
	}
	return n
}

func TestRenderSampleProducesPDF(t *testing.T) {
	root := writeTestPNG(t, "table.png")
	out, err := Render(sampleNote, Options{AttachmentsRoot: root})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !bytes.HasPrefix(out, []byte("%PDF-")) {
		t.Fatalf("输出不是 PDF：%q", out[:min(len(out), 16)])
	}
	if len(out) < 4<<10 {
		t.Fatalf("PDF 体积过小：%d 字节", len(out))
	}
	if pages := countPages(out); pages < 2 {
		t.Fatalf("样例应超过一页，实际 %d 页", pages)
	}
}

func TestRenderEmptyContent(t *testing.T) {
	for _, s := range []string{"", "   ", "\n\n\t \n", "\r\n"} {
		if _, err := Render(s, Options{}); !errors.Is(err, ErrEmptyContent) {
			t.Fatalf("Render(%q) 应返回 ErrEmptyContent，实际 %v", s, err)
		}
	}
}

func TestRenderLongDocumentPaginates(t *testing.T) {
	var b strings.Builder
	b.WriteString("# 长文档\n\n")
	for i := 0; i < 240; i++ {
		b.WriteString("第 ")
		b.WriteString(strings.Repeat("段", 40))
		b.WriteString(" 内容，用来把文档撑到多页。\n\n")
	}
	long, err := Render(b.String(), Options{})
	if err != nil {
		t.Fatalf("Render long: %v", err)
	}
	if pages := countPages(long); pages < 3 {
		t.Fatalf("长文档应分多页，实际 %d 页", pages)
	}
	short, err := Render("# 短\n\n一段。\n", Options{})
	if err != nil {
		t.Fatalf("Render short: %v", err)
	}
	if len(long) <= len(short) {
		t.Fatalf("长文档体积应大于短文档：%d vs %d", len(long), len(short))
	}
	if pages := countPages(short); pages != 1 {
		t.Fatalf("短文档应为一页，实际 %d 页", pages)
	}
}

func TestRenderPathologicalMarkdownDoesNotPanic(t *testing.T) {
	cases := []string{
		"```go\n未闭合的代码围栏",
		"````\n依然未闭合",
		"   缩进代码块\n    更深",
		"| a | b |\n| --- |\n| 1 | 2 | 3 | 4 |",
		"| 只有一个竖线 |\n| --- |",
		"| | |\n| --- | --- |\n| | |",
		strings.Repeat("> ", 40) + "很深的引用",
		strings.Repeat("- ", 30) + "很深的列表",
		"- \n- \n- \n",
		"1. \n2. \n",
		strings.Repeat("A", 5000),
		strings.Repeat("，", 2000),
		"# \n## \n### \n",
		"***\n___\n---\n",
		"![](/attachments/../../../../etc/passwd)",
		"![x](/attachments/%2e%2e%2f%2e%2e%2fsecret.png)",
		"![x](http://example.com/a.png)",
		"![x](data:image/png;base64,iVBORw0KGgo=)",
		"![x](attachments/missing.png)",
		"[空链接]()\n\n[坏链接](javascript:alert(1))",
		"<div>原样 HTML 块</div>\n\n<p>再来一个</p>",
		"| 表格 |\n| --- |\n" + strings.Repeat("| 很长的单元格内容 |\n", 60),
		"text with \x00 nul and \ufffd invalid",
	}
	for i, c := range cases {
		out, err := Render(c, Options{AttachmentsRoot: t.TempDir()})
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if !bytes.HasPrefix(out, []byte("%PDF-")) {
			t.Fatalf("case %d 输出不是 PDF", i)
		}
	}
}

func TestLoadAttachmentRules(t *testing.T) {
	root := writeTestPNG(t, "ok.png")
	// 附件目录外放一个文件，确认不会被越权读到（/attachments/../outside.png）
	outside := filepath.Join(filepath.Dir(root), "outside.png")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	r := &renderer{opts: Options{AttachmentsRoot: root}}

	if tp, data, ok := r.loadAttachment("/attachments/ok.png"); !ok || tp != "PNG" || len(data) == 0 {
		t.Fatalf("正常附件应可读：ok=%v tp=%q len=%d", ok, tp, len(data))
	}
	// 百分号编码的中文名 / 带查询串
	bad := []string{
		"",
		"/attachments/../outside.png",
		"/attachments/..%2f..%2foutside.png",
		"/attachments/sub/../../outside.png",
		"attachments\\..\\outside.png",
		"/etc/passwd",
		"/attachments/",
		"https://example.com/a.png",
		"//example.com/a.png",
		"data:image/png;base64,AAAA",
		"/attachments/photo.webp",  // fpdf 不支持 webp
		"/attachments/missing.png", // 文件不存在
		"/attachments/dir",         // 目录
		"/attachments/ok.png.exe",  // 扩展名不在白名单
		"/attachments/ok.png/../../x.png",
		"/api/notes/x.png",
		"relative/path.png",
	}
	for _, dest := range bad {
		if tp, data, ok := r.loadAttachment(dest); ok {
			t.Fatalf("不应读取 %q：tp=%q len=%d", dest, tp, len(data))
		}
	}
	// 没有配置附件根目录时一律拒绝
	empty := &renderer{}
	if _, _, ok := empty.loadAttachment("/attachments/ok.png"); ok {
		t.Fatal("AttachmentsRoot 为空时不应读到任何图片")
	}
}

func TestDistributeWidths(t *testing.T) {
	avail := 178.0
	const pad, minW = 3.6, 9.0
	// 内容都很窄：撑满版心
	w := distributeWidths([]float64{10, 10, 10}, avail, pad, minW)
	sum := 0.0
	for _, v := range w {
		sum += v
		if v < minW-0.001 {
			t.Fatalf("列宽小于最小宽度：%v", w)
		}
	}
	if sum < avail-0.01 || sum > avail+0.01 {
		t.Fatalf("窄内容应撑满版心：sum=%.3f w=%v", sum, w)
	}
	// 内容超宽：压缩后不超版心
	wide := make([]float64, 12)
	for i := range wide {
		wide[i] = 60
	}
	w2 := distributeWidths(wide, avail, pad, minW)
	sum = 0
	for _, v := range w2 {
		sum += v
		if v < minW-0.001 {
			t.Fatalf("压缩后列宽低于下限：%v", w2)
		}
	}
	if sum > avail+0.01 {
		t.Fatalf("压缩后总宽超出：sum=%.3f", sum)
	}
	// 极窄可用宽度（列数特别多）也不能返回负数 / NaN
	w3 := distributeWidths(make([]float64, 40), 30, pad, minW)
	for _, v := range w3 {
		if !(v > 0) {
			t.Fatalf("列宽非法：%v", w3)
		}
	}
	// 空表
	if got := distributeWidths(nil, avail, pad, minW); len(got) != 0 {
		t.Fatalf("空表应返回空切片：%v", got)
	}
}

func TestRenderWithNilOptionsUsesPlaceholders(t *testing.T) {
	out, err := Render("![图](/attachments/table.png)\n\n正文\n", Options{})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !bytes.HasPrefix(out, []byte("%PDF-")) {
		t.Fatal("输出不是 PDF")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
