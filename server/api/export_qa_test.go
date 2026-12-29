package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// qaPostExport 发一次导出请求，返回状态码、响应头与原始响应体。
func qaPostExport(t *testing.T, baseURL, content string) (int, http.Header, []byte) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"content": content})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	resp, err := http.Post(baseURL+"/api/export/pdf", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post export: %v", err)
	}
	defer resp.Body.Close()
	raw := new(bytes.Buffer)
	if _, err := raw.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, resp.Header, raw.Bytes()
}

// 导出的响应头契约：Content-Type / Content-Length / Cache-Control / Content-Disposition 都得对。
func TestQAExportPDFHeaders(t *testing.T) {
	srv, _ := newTestServer(t)

	status, hdr, raw := qaPostExport(t, srv.URL, "# 周会纪要\n\n正文一段。\n")
	if status != 200 {
		t.Fatalf("status = %d", status)
	}
	if !bytes.HasPrefix(raw, []byte("%PDF-")) {
		t.Fatalf("响应体不是 PDF：%q", raw[:min(len(raw), 16)])
	}
	if ct := hdr.Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cl := hdr.Get("Content-Length"); cl != strconv.Itoa(len(raw)) {
		t.Fatalf("Content-Length = %q，实际 %d", cl, len(raw))
	}
	if cc := hdr.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	cd := hdr.Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("Content-Disposition 不是附件：%q", cd)
	}
	// ASCII 兜底名必须存在，且不能夹带非 ASCII / 引号（否则头会被截断）
	if !strings.Contains(cd, `filename="`) {
		t.Fatalf("缺少 ASCII 兜底 filename：%q", cd)
	}
	// RFC 5987：filename*=UTF-8''<pct-encoded>，编码后只能出现 attr-char 与 %XX
	const marker = "filename*=UTF-8''"
	i := strings.Index(cd, marker)
	if i < 0 {
		t.Fatalf("缺少 filename*：%q", cd)
	}
	enc := cd[i+len(marker):]
	if enc == "" {
		t.Fatalf("filename* 为空：%q", cd)
	}
	for _, c := range enc {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			strings.ContainsRune("!#$&+-.^_`|~%", c)
		if !ok {
			t.Fatalf("filename* 含非法字符 %q：%s", c, enc)
		}
	}
	if enc != encodeRFC5987("周会纪要.pdf") {
		t.Fatalf("filename* = %q，期望 %q", enc, encodeRFC5987("周会纪要.pdf"))
	}

	// 每种响应头组合下，响应体都必须是完整 PDF（以 %%EOF 收尾）
	if !bytes.Contains(raw[len(raw)-64:], []byte("%%EOF")) {
		t.Fatalf("PDF 没有以 %%EOF 收尾")
	}
}

// 清洗后的文件名：非法字符换空格、空标题回退「无标题」、标点标题也不为空。
func TestQAExportPDFFileNameSanitize(t *testing.T) {
	cases := []struct{ md, want string }{
		{"# 项目: 复盘/计划? 2026\n\n正文", "项目 复盘 计划 2026.pdf"},
		{"# a*b\"c<d>e|f\n\n正文", "a b c d e f.pdf"},
		{"# 只有控制字符\u0007标题\n\n正文", "只有控制字符 标题.pdf"},
		{"   \n\n正文", "正文.pdf"},    // 标题取第一个非空行
		{"# ///\n\n正文", "无标题.pdf"}, // 标题全是非法字符 → 回退「无标题」
		{"# \n\n正文", "#.pdf"},      // 只有井号：合法文件名，不强制回退
		{"# --- \n\n正文", "---.pdf"},
		{"# 标题里有 `code` 与 **粗体**\n\n正文", "标题里有 code 与 粗体.pdf"},
	}
	for _, c := range cases {
		if got := exportFileName(c.md); got != c.want {
			t.Fatalf("exportFileName(%q) = %q，期望 %q", c.md, got, c.want)
		}
	}
	// 清洗后的文件名里不允许出现 Windows 非法字符
	for _, c := range cases {
		got := exportFileName(c.md)
		if strings.ContainsAny(got, `\/:*?"<>|`) {
			t.Fatalf("文件名仍含非法字符：%q", got)
		}
	}
}

// 导出是纯函数式的：不动笔记、不动会话偏好；笔记被删除后照样能导出正文。
func TestQAExportPDFDoesNotTouchStore(t *testing.T) {
	srv, st := newTestServer(t)
	code, out := doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{
		"dir": "root/inbox", "content": "# 会被删的笔记\n\n正文\n",
	})
	if code != 201 {
		t.Fatalf("create = %d %v", code, out)
	}
	id, _ := out["id"].(string)

	before, err := st.AllNoteMeta(), error(nil)
	if err != nil {
		t.Fatal(err)
	}
	// 导出正文里引用一个已删除的笔记 id：导出只按正文渲染，不查笔记
	status, _, raw := qaPostExport(t, srv.URL, "# 导出\n\n引用 note:"+id+" 不存在的笔记\n")
	if status != 200 || !bytes.HasPrefix(raw, []byte("%PDF-")) {
		t.Fatalf("导出失败：%d", status)
	}
	if n := len(st.AllNoteMeta()); n != len(before) {
		t.Fatalf("导出改变了笔记数量：%d → %d", len(before), n)
	}
	// 删掉笔记后再导出同样内容仍然成功
	if code, _ := doJSON(t, "DELETE", srv.URL+"/api/notes/"+id, nil); code != 200 {
		t.Fatalf("delete = %d", code)
	}
	if status, _, raw := qaPostExport(t, srv.URL, "# 导出\n\n正文\n"); status != 200 || !bytes.HasPrefix(raw, []byte("%PDF-")) {
		t.Fatalf("删除笔记后导出失败：%d", status)
	}
	if n := len(st.AllNoteMeta()); n != len(before)-1 {
		t.Fatalf("导出后又多出笔记：%d", n)
	}
	// 也不该顺手改会话偏好
	code, ui := doJSON(t, "GET", srv.URL+"/api/ui", nil)
	if code != 200 {
		t.Fatalf("ui = %d", code)
	}
	if sel, _ := ui["selected"].(string); sel != "" {
		t.Fatalf("导出改动了会话偏好：selected=%q", sel)
	}
}

// 非法请求：方法不对 / 非法 JSON / 空正文 / 多余字段 / 数组而非对象。
func TestQAExportPDFBadRequests(t *testing.T) {
	srv, _ := newTestServer(t)

	// 只接受 POST：其余方法一律 405，且必须是本服务的 JSON 错误信封
	for _, method := range []string{"GET", "PUT", "DELETE", "PATCH"} {
		req, err := http.NewRequest(method, srv.URL+"/api/export/pdf", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 405 {
			t.Fatalf("%s /api/export/pdf = %d，期望 405（%s）", method, resp.StatusCode, raw)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Fatalf("%s 405 响应 Content-Type = %q，期望 JSON", method, ct)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s 405 响应不是合法 JSON：%s", method, raw)
		}
		if got := errCode(out); got != "method_not_allowed" {
			t.Fatalf("%s 405 error.code = %q，期望 method_not_allowed", method, got)
		}
	}

	// 非法 JSON / 类型不对 / 空 body → 400 且是 JSON 错误信封
	bad := []struct {
		name, body string
		wantCode   string
	}{
		{"非法 JSON", "{not json", "bad_request"},
		{"类型不对", `{"content":123}`, "bad_request"},
		{"数组而非对象", `[1,2,3]`, "bad_request"},
		{"空 body", "", "empty_note"},
		{"content 为 null", `{"content":null}`, "empty_note"},
		{"只有空白", `{"content":" \t\n "}`, "empty_note"},
		{"只有换行符", `{"content":"\r\n\r\n"}`, "empty_note"},
	}
	for _, c := range bad {
		resp, err := http.Post(srv.URL+"/api/export/pdf", "application/json", strings.NewReader(c.body))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		raw := new(bytes.Buffer)
		_, _ = raw.ReadFrom(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("%s: status = %d（%s）", c.name, resp.StatusCode, raw.String())
		}
		var out map[string]any
		if err := json.Unmarshal(raw.Bytes(), &out); err != nil {
			t.Fatalf("%s: 错误响应不是 JSON：%s", c.name, raw.String())
		}
		if got := errCode(out); got != c.wantCode {
			t.Fatalf("%s: error.code = %q，期望 %q", c.name, got, c.wantCode)
		}
	}
}

// 并发导出：字体解压走 sync.Once，多个请求同时进来都要拿到完整 PDF。
func TestQAExportPDFConcurrent(t *testing.T) {
	srv, _ := newTestServer(t)
	const n = 10
	var wg sync.WaitGroup
	statuses := make([]int, n)
	sizes := make([]int, n)
	md := "# 并发导出\n\n" + strings.Repeat("这是一段并发导出用的中文正文，含 `code` 与 **粗体**。\n\n", 15)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			status, _, raw := qaPostExport(t, srv.URL, md)
			statuses[i], sizes[i] = status, len(raw)
		}(i)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		if statuses[i] != 200 {
			t.Fatalf("第 %d 个并发请求状态 %d", i, statuses[i])
		}
		if sizes[i] != sizes[0] {
			t.Fatalf("第 %d 个并发请求体积 %d 与 %d 不一致", i, sizes[i], sizes[0])
		}
	}
}

// 正文含非 BMP 字符（emoji / 生僻字）时不得 5xx：
// 现网表现是 fpdf 的 CID 字体映射越界 panic，被 Recoverer 兜成 500 空响应。
func TestQAExportPDFNonBMPContent(t *testing.T) {
	srv, _ := newTestServer(t)
	cases := []struct{ name, md string }{
		{"正文 emoji", "# 上线记录\n\n今天上线了 🚀 很顺利 👍\n"},
		{"标题 emoji", "# 🚀 上线记录\n\n正文\n"},
		{"表格 emoji", "| 状态 | 说明 |\n| --- | --- |\n| 🙂 | 待确认 |\n"},
		{"代码 emoji", "```js\nconst ok = '✅';\nconst list = [🙂, 🚀];\n```\n"},
	}
	for _, c := range cases {
		status, _, raw := qaPostExport(t, srv.URL, c.md)
		if status != 200 {
			t.Errorf("%s: status = %d（body=%q），期望 200", c.name, status, string(raw[:min(len(raw), 120)]))
			continue
		}
		if !bytes.HasPrefix(raw, []byte("%PDF-")) {
			t.Errorf("%s: 响应体不是 PDF", c.name)
		}
	}
}

// 正文里引用缺失 / 外链 / data URI / 穿越路径图片：都要 200 且降级成占位文字。
func TestQAExportPDFImageFallbacks(t *testing.T) {
	srv, _ := newTestServer(t)
	md := "# 图片降级\n\n" +
		"![缺失本地图](/attachments/not-exist.png)\n\n" +
		"![外链图](https://example.com/a.png)\n\n" +
		"![dataURI](data:image/png;base64,iVBORw0KGgo=)\n\n" +
		"![穿越](/attachments/../go.mod)\n\n" +
		"![webp](/attachments/photo.webp)\n\n" +
		"行内图片 ![小图](/attachments/x.png) 混在文字里\n\n" +
		"结尾正文\n"
	status, _, raw := qaPostExport(t, srv.URL, md)
	if status != 200 {
		t.Fatalf("status = %d", status)
	}
	if !bytes.HasPrefix(raw, []byte("%PDF-")) {
		t.Fatal("响应体不是 PDF")
	}
}
