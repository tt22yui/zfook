package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tt22yui/zfook/store"
)

func newTestServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	dist := fstest.MapFS{
		"index.html":  {Data: []byte("<html>zfook</html>")},
		"assets/a.js": {Data: []byte("console.log(1)")},
	}
	srv := httptest.NewServer(New(st, dist))
	t.Cleanup(func() {
		srv.Close()
		st.Close()
	})
	return srv, st
}

func doJSON(t *testing.T, method, url string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func TestHealthAndSPA(t *testing.T) {
	srv, _ := newTestServer(t)
	code, out := doJSON(t, "GET", srv.URL+"/api/health", nil)
	if code != 200 || out["ok"] != true || out["version"] != Version {
		t.Fatalf("health = %d %v", code, out)
	}
	// 未知 API 返回 JSON 404
	code, out = doJSON(t, "GET", srv.URL+"/api/nope", nil)
	if code != 404 || out["error"] == nil {
		t.Fatalf("api 404 = %d %v", code, out)
	}
	// 前端路由兜底到 index.html
	resp, err := http.Get(srv.URL + "/some/spa/route")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "zfook") {
		t.Fatalf("spa fallback = %d %q", resp.StatusCode, b)
	}
	// 静态资源
	resp2, _ := http.Get(srv.URL + "/assets/a.js")
	b2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 200 || !strings.Contains(string(b2), "console.log") {
		t.Fatalf("static asset = %d %q", resp2.StatusCode, b2)
	}
}

// findAPITreeDir 在 /api/tree 的 root 节点树下按路径找目录节点。
func findAPITreeDir(node map[string]any, path string) map[string]any {
	if node["path"] == path {
		return node
	}
	dirs, _ := node["dirs"].([]any)
	for _, d := range dirs {
		if m, ok := d.(map[string]any); ok {
			if hit := findAPITreeDir(m, path); hit != nil {
				return hit
			}
		}
	}
	return nil
}

func TestNotesAPI(t *testing.T) {
	srv, _ := newTestServer(t)

	// 空笔记 400
	code, out := doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{"dir": "root/inbox", "content": "   "})
	if code != 400 || errCode(out) != "empty_note" {
		t.Fatalf("empty note = %d %v", code, out)
	}

	// 新建 201
	doJSON(t, "POST", srv.URL+"/api/dirs", map[string]any{"path": "root/notes/技术"})
	code, out = doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{
		"dir": "root/notes/技术", "content": "第一篇笔记\n\n正文 降维打击 #测试",
	})
	if code != 201 {
		t.Fatalf("create = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	dir, _ := out["dir"].(string)
	if id == "" || strings.Contains(id, "/") || dir != "root/notes/技术" {
		t.Fatalf("id = %q dir = %q", id, dir)
	}

	// 读单篇
	code, out = doJSON(t, "GET", srv.URL+"/api/notes/"+id, nil)
	if code != 200 || !strings.Contains(out["content"].(string), "第一篇笔记") {
		t.Fatalf("get = %d %v", code, out)
	}

	// 更新
	code, out = doJSON(t, "PUT", srv.URL+"/api/notes/"+id, map[string]any{"content": "改过\n\n正文 降维打击"})
	if code != 200 || !strings.HasPrefix(out["content"].(string), "改过") {
		t.Fatalf("update = %d %v", code, out)
	}

	// 不存在的笔记 404 / 非法 id 400
	code, out = doJSON(t, "GET", srv.URL+"/api/notes/zzzz9999", nil)
	if code != 404 || errCode(out) != "not_found" {
		t.Fatalf("404 = %d %v", code, out)
	}
	code, out = doJSON(t, "GET", srv.URL+"/api/notes/inbox/none.md", nil)
	if code != 400 || errCode(out) != "invalid_id" {
		t.Fatalf("invalid id = %d %v", code, out)
	}

	// 树
	code, out = doJSON(t, "GET", srv.URL+"/api/tree", nil)
	rootNode, _ := out["root"].(map[string]any)
	if code != 200 || rootNode == nil || rootNode["path"] != "root" || out["roots"] != nil {
		t.Fatalf("tree = %d %v", code, out)
	}

	// 搜索
	code, out = doJSON(t, "GET", srv.URL+"/api/search?q=%E9%99%8D%E7%BB%B4%E6%89%93%E5%87%BB", nil)
	items, _ := out["items"].([]any)
	if code != 200 || len(items) != 1 {
		t.Fatalf("search = %d %v", code, out)
	}

	// 标签：正文里的 #测试 在更新时已被删掉，标签随之同步移除
	code, out = doJSON(t, "GET", srv.URL+"/api/tags", nil)
	if code != 200 || len(out["items"].([]any)) != 0 {
		t.Fatalf("tags = %d %v", code, out)
	}

	// 删除 → 回收站 → 恢复 → 再删 → 彻底删除
	code, _ = doJSON(t, "DELETE", srv.URL+"/api/notes/"+id, nil)
	if code != 200 {
		t.Fatalf("delete = %d", code)
	}
	code, out = doJSON(t, "GET", srv.URL+"/api/trash", nil)
	titems := out["items"].([]any)
	if code != 200 || len(titems) != 1 {
		t.Fatalf("trash list = %d %v", code, out)
	}
	if dl := titems[0].(map[string]any)["daysLeft"].(float64); dl != 30 {
		t.Fatalf("daysLeft = %v", dl)
	}
	code, out = doJSON(t, "POST", srv.URL+"/api/trash/restore", map[string]any{"id": id})
	if code != 200 {
		t.Fatalf("restore = %d %v", code, out)
	}
	doJSON(t, "DELETE", srv.URL+"/api/notes/"+id, nil)
	code, out = doJSON(t, "DELETE", srv.URL+"/api/trash/"+id, nil)
	if code != 200 {
		t.Fatalf("destroy = %d %v", code, out)
	}
	code, out = doJSON(t, "DELETE", srv.URL+"/api/trash/"+id, nil)
	if code != 404 {
		t.Fatalf("destroy again = %d %v", code, out)
	}
}

func TestNoteTitleAPI(t *testing.T) {
	srv, _ := newTestServer(t)
	doJSON(t, "POST", srv.URL+"/api/dirs", map[string]any{"path": "root/inbox"})
	long := strings.Repeat("甲", 40)
	// 新建：标题为空 → 取正文首行前 30 字
	code, out := doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{
		"dir": "root/inbox", "content": "# " + long + "\n\n正文\n",
	})
	if code != 201 {
		t.Fatalf("create = %d %v", code, out)
	}
	id := out["id"].(string)
	want30 := strings.Repeat("甲", 30)
	if got := out["title"]; got != want30 {
		t.Fatalf("fallback title = %v，期望 %q", got, want30)
	}
	// 新建：显式标题优先
	code, out = doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{
		"dir": "root/inbox", "title": "手写标题", "content": "正文第一行\n",
	})
	if code != 201 || out["title"] != "手写标题" {
		t.Fatalf("custom title = %d %v", code, out)
	}
	customID := out["id"].(string)
	// 更新：带标题保留标题
	code, out = doJSON(t, "PUT", srv.URL+"/api/notes/"+id, map[string]any{
		"title": "改过标题", "content": "新正文第一行\n",
	})
	if code != 200 || out["title"] != "改过标题" {
		t.Fatalf("update with title = %d %v", code, out)
	}
	// 更新：标题空 → 按新正文回填
	code, out = doJSON(t, "PUT", srv.URL+"/api/notes/"+customID, map[string]any{
		"title": "  ", "content": "> 新首行\n\n正文\n",
	})
	if code != 200 || out["title"] != "新首行" {
		t.Fatalf("update empty title = %d %v", code, out)
	}
	// 更新：不传标题（旧客户端）→ 按正文首行派生
	code, out = doJSON(t, "PUT", srv.URL+"/api/notes/"+id, map[string]any{
		"content": "旧客户端正文首行\n",
	})
	if code != 200 || out["title"] != "旧客户端正文首行" {
		t.Fatalf("update without title = %d %v", code, out)
	}
	// 目录树也展示笔记标题
	code, out = doJSON(t, "GET", srv.URL+"/api/tree", nil)
	rootNode, _ := out["root"].(map[string]any)
	if code != 200 || rootNode == nil {
		t.Fatalf("tree = %d %v", code, out)
	}
	inbox := findAPITreeDir(rootNode, "root/inbox")
	notes, _ := inbox["notes"].([]any)
	found := false
	for _, n := range notes {
		if n.(map[string]any)["title"] == "旧客户端正文首行" {
			found = true
		}
	}
	if !found {
		t.Fatalf("tree 未返回更新后的标题：%v", notes)
	}
}

func TestDirsMoveUIUpload(t *testing.T) {
	srv, _ := newTestServer(t)

	// 建目录
	code, out := doJSON(t, "POST", srv.URL+"/api/dirs", map[string]any{"path": "root/notes/产品/规划"})
	if code != 201 || out["path"] != "root/notes/产品/规划" {
		t.Fatalf("dir = %d %v", code, out)
	}
	// 非法目录
	code, _ = doJSON(t, "POST", srv.URL+"/api/dirs", map[string]any{"path": "../evil"})
	if code != 400 {
		t.Fatalf("bad dir = %d", code)
	}

	// 新建笔记并移动（id 不变，dir 改变，可指定 index）
	_, out = doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{"dir": "root/inbox", "content": "移动测试\n正文"})
	id := out["id"].(string)
	code, out = doJSON(t, "POST", srv.URL+"/api/notes/move", map[string]any{"id": id, "dir": "root/notes/产品/规划", "index": 0})
	if code != 200 || out["id"].(string) != id || out["dir"].(string) != "root/notes/产品/规划" {
		t.Fatalf("move = %d %v", code, out)
	}
	// 目录移动 / 重排
	code, _ = doJSON(t, "POST", srv.URL+"/api/dirs", map[string]any{"path": "root/notes/产品/路线"})
	if code != 201 {
		t.Fatalf("create second dir = %d", code)
	}
	// 把子目录提到 notes 顶层（跨父移动）
	code, out = doJSON(t, "POST", srv.URL+"/api/dirs/move", map[string]any{"path": "root/notes/产品/路线", "parent": "root/notes", "index": 0})
	if code != 200 || out["path"] != "root/notes/路线" {
		t.Fatalf("dir cross-parent move = %d %v", code, out)
	}
	// 再移动到 notes/产品/规划 下
	code, out = doJSON(t, "POST", srv.URL+"/api/dirs/move", map[string]any{"path": "root/notes/路线", "parent": "root/notes/产品/规划", "index": 0})
	if code != 200 || out["path"] != "root/notes/产品/规划/路线" {
		t.Fatalf("dir move = %d %v", code, out)
	}
	// 目录重命名
	code, out = doJSON(t, "PUT", srv.URL+"/api/dirs/root/notes/产品/规划", map[string]any{"to": "root/notes/产品/计划"})
	if code != 200 || out["path"] != "root/notes/产品/计划" {
		t.Fatalf("dir rename = %d %v", code, out)
	}
	// 笔记跟随目录改名
	code, out = doJSON(t, "GET", srv.URL+"/api/notes/"+id, nil)
	if code != 200 || out["dir"] != "root/notes/产品/计划" {
		t.Fatalf("note dir after rename = %d %v", code, out)
	}

	// 删除目录：空目录直接删；非空目录连同笔记一起进回收站；根目录 400
	code, _ = doJSON(t, "POST", srv.URL+"/api/dirs", map[string]any{"path": "root/notes/临时空目录"})
	if code != 201 {
		t.Fatalf("create empty dir = %d", code)
	}
	code, out = doJSON(t, "DELETE", srv.URL+"/api/dirs/root/notes/临时空目录", nil)
	if code != 200 || out["ok"] != true || out["trashed"] != float64(0) {
		t.Fatalf("delete empty dir = %d %v", code, out)
	}
	code, out = doJSON(t, "DELETE", srv.URL+"/api/dirs/root/notes/临时空目录", nil)
	if code != 404 || errCode(out) != "not_found" {
		t.Fatalf("delete missing dir = %d %v", code, out)
	}
	// 非空目录（含子目录与笔记）：整棵子树删除，笔记移入回收站
	code, out = doJSON(t, "DELETE", srv.URL+"/api/dirs/root/notes/产品/计划", nil)
	if code != 200 || out["ok"] != true || out["trashed"] != float64(1) {
		t.Fatalf("delete non-empty dir = %d %v", code, out)
	}
	code, out = doJSON(t, "GET", srv.URL+"/api/notes/"+id, nil)
	if code != 404 {
		t.Fatalf("note in deleted dir should be gone = %d %v", code, out)
	}
	code, out = doJSON(t, "GET", srv.URL+"/api/trash", nil)
	items, _ := out["items"].([]any)
	if code != 200 || len(items) != 1 || items[0].(map[string]any)["id"] != id {
		t.Fatalf("trash after dir delete = %d %v", code, out)
	}
	// 容器 root 受保护，不可删 / 不可改名 / 不可移动
	code, out = doJSON(t, "DELETE", srv.URL+"/api/dirs/root", nil)
	if code != 400 || errCode(out) != "root_protected" {
		t.Fatalf("delete root dir = %d %v", code, out)
	}
	code, out = doJSON(t, "PUT", srv.URL+"/api/dirs/root", map[string]any{"to": "root/改名"})
	if code != 400 || errCode(out) != "root_protected" {
		t.Fatalf("rename root dir = %d %v", code, out)
	}
	code, out = doJSON(t, "POST", srv.URL+"/api/dirs/move", map[string]any{"path": "root", "parent": "root/notes", "index": 0})
	if code != 400 || errCode(out) != "root_protected" {
		t.Fatalf("move root dir = %d %v", code, out)
	}

	// UI 偏好
	code, _ = doJSON(t, "PUT", srv.URL+"/api/ui", map[string]any{"theme": "light", "autosaveMin": 10})
	if code != 200 {
		t.Fatalf("put ui = %d", code)
	}
	code, out = doJSON(t, "GET", srv.URL+"/api/ui", nil)
	if code != 200 || out["theme"] != "light" {
		t.Fatalf("get ui = %d %v", code, out)
	}

	// 上传图片（multipart）
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "shot.png")
	fw.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0})
	mw.Close()
	resp, err := http.Post(srv.URL+"/api/upload", mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var up map[string]any
	_ = json.Unmarshal(raw, &up)
	if resp.StatusCode != 200 || up["code"].(float64) != 0 {
		t.Fatalf("upload = %d %s", resp.StatusCode, raw)
	}
	url, _ := up["url"].(string)
	if !strings.HasPrefix(url, "/attachments/") {
		t.Fatalf("upload url = %q", url)
	}
	// 上传的文件可访问
	resp2, err := http.Get(srv.URL + url)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("attachment fetch = %d", resp2.StatusCode)
	}

	// 重建索引
	code, _ = doJSON(t, "POST", srv.URL+"/api/reindex", nil)
	if code != 200 {
		t.Fatalf("reindex = %d", code)
	}
}

func errCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	if e == nil {
		return ""
	}
	s, _ := e["code"].(string)
	return s
}

// exportPDFTestNote 导出验收用的正文（中文标题 + 常见排版元素 + 表格）。
const exportPDFTestNote = "# 项目复盘 · 2026\n\n正文第一段，**加粗**、`code`、[链接](https://example.com)。\n\n- 列表项\n- 第二项\n\n> 引用\n\n```go\nfmt.Println(\"hi\")\n```\n\n| A | B |\n| --- | --- |\n| 1 | 2 |\n"

// doRaw 发一个任意请求并返回原始响应（用于二进制响应体）。
func doRaw(t *testing.T, method, url string, body []byte, contentType string) (*http.Response, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, raw
}

// TestExportPDF 后台 PDF 导出：200 返回 PDF 流，空笔记 400，方法不允许 / 非法 JSON 报错。
func TestExportPDF(t *testing.T) {
	srv, _ := newTestServer(t)

	// 正常导出：JSON 请求体 → application/pdf 附件流
	resp, raw := doRaw(t, "POST", srv.URL+"/api/export/pdf",
		[]byte(`{"content":`+mustJSON(t, exportPDFTestNote)+`}`), "application/json")
	if resp.StatusCode != 200 {
		t.Fatalf("export pdf = %d %s", resp.StatusCode, raw)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if !bytes.HasPrefix(raw, []byte("%PDF-")) {
		t.Fatalf("响应体不是 PDF：%q", raw[:min(len(raw), 16)])
	}
	if len(raw) < 4<<10 {
		t.Fatalf("PDF 过小：%d 字节", len(raw))
	}
	cd := resp.Header.Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, ".pdf") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	// 中文标题按 RFC 5987 编码进 filename*
	if !strings.Contains(cd, "filename*=UTF-8''") {
		t.Fatalf("Content-Disposition 缺少 filename*：%q", cd)
	}
	wantName := encodeRFC5987("项目复盘 · 2026.pdf")
	if !strings.Contains(cd, wantName) {
		t.Fatalf("filename* 不含期望文件名 %q：%s", wantName, cd)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if cl := resp.Header.Get("Content-Length"); cl != strconv.Itoa(len(raw)) {
		t.Fatalf("Content-Length = %q，实际 %d", cl, len(raw))
	}

	// 空笔记 → 400 empty_note
	code, out := doJSON(t, "POST", srv.URL+"/api/export/pdf", map[string]any{"content": "   \n"})
	if code != 400 || errCode(out) != "empty_note" {
		t.Fatalf("空笔记 = %d %v", code, out)
	}
	// 缺字段 / 非法 JSON → 400
	code, out = doJSON(t, "POST", srv.URL+"/api/export/pdf", map[string]any{})
	if code != 400 || errCode(out) != "empty_note" {
		t.Fatalf("空请求体 = %d %v", code, out)
	}
	if resp, raw := doRaw(t, "POST", srv.URL+"/api/export/pdf", []byte("{not json"), "application/json"); resp.StatusCode != 400 || !bytes.Contains(raw, []byte("bad_request")) {
		t.Fatalf("非法 JSON = %d %s", resp.StatusCode, raw)
	}
	// 超出体积上限（> 8MB）→ 413 too_large（与「非法 JSON」的 400 区分开）
	big := bytes.Repeat([]byte("长"), 5<<20) // 10MB 左右
	if resp, raw := doRaw(t, "POST", srv.URL+"/api/export/pdf", append(append([]byte(`{"content":"`), big...), []byte(`"}`)...), "application/json"); resp.StatusCode != http.StatusRequestEntityTooLarge || !bytes.Contains(raw, []byte("too_large")) {
		t.Fatalf("超大请求体 = %d %s", resp.StatusCode, raw)
	}
	// 只允许 POST：其它方法 405，且响应体是 JSON 错误信封（不是 chi 默认的纯文本）
	for _, method := range []string{"GET", "PUT", "DELETE", "PATCH"} {
		resp, raw := doRaw(t, method, srv.URL+"/api/export/pdf", nil, "")
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s /api/export/pdf = %d（期望 405）", method, resp.StatusCode)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s /api/export/pdf 405 响应不是 JSON：%s", method, raw)
		}
		if got := errCode(out); got != "method_not_allowed" {
			t.Fatalf("%s /api/export/pdf error.code = %q，期望 method_not_allowed", method, got)
		}
	}
	// 请求体带独立标题时 filename* 用笔记标题
	respTitle, rawTitle := doRaw(t, "POST", srv.URL+"/api/export/pdf",
		[]byte(`{"title":"手写导出标题","content":"正文\n"}`), "application/json")
	if respTitle.StatusCode != 200 || !bytes.HasPrefix(rawTitle, []byte("%PDF-")) {
		t.Fatalf("带标题导出 = %d", respTitle.StatusCode)
	}
	if cd := respTitle.Header.Get("Content-Disposition"); !strings.Contains(cd, encodeRFC5987("手写导出标题.pdf")) {
		t.Fatalf("带标题 Content-Disposition = %q", cd)
	}
	// 标题里的非法文件名字符被清洗
	if got := exportFileNameFor("手写: 标题/测试? 计划", "正文\n"); got != "手写 标题 测试 计划.pdf" {
		t.Fatalf("exportFileNameFor = %q", got)
	}
	if got := exportFileName("# 非法: 标题/测试? 计划\n\n正文\n"); got != "非法 标题 测试 计划.pdf" {
		t.Fatalf("exportFileName = %q", got)
	}
	if got := exportFileName("   \n\n"); got != "无标题.pdf" {
		t.Fatalf("空标题回退 = %q", got)
	}
	// 正文里提到不存在的附件也不会 500（降级成占位文字）
	if resp, raw := doRaw(t, "POST", srv.URL+"/api/export/pdf",
		[]byte(`{"content":"![图](/attachments/none.png)\n\n![外链](https://example.com/a.png)\n"}`), "application/json"); resp.StatusCode != 200 || !bytes.HasPrefix(raw, []byte("%PDF-")) {
		t.Fatalf("缺图导出 = %d %s", resp.StatusCode, raw)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// cacheControlFor 的策略：带 hash 的构建产物长缓存，其余一律每次校验。
func TestCacheControlFor(t *testing.T) {
	cases := map[string]string{
		"assets/index-BFkNRJ8b.js":  "public, max-age=31536000, immutable",
		"assets/index-P8sjtPAf.css": "public, max-age=31536000, immutable",
		"assets/vditor/index.css":   "public, max-age=31536000, immutable",
		"favicon.png":               "no-cache",
		"vditor/dist/index.css":     "no-cache",
		"index.html":                "no-cache",
	}
	for in, want := range cases {
		if got := cacheControlFor(in); got != want {
			t.Errorf("cacheControlFor(%q) = %q, want %q", in, got, want)
		}
	}
}

// 静态资源缓存头 + 基础安全响应头。
func TestStaticCacheAndSecurityHeaders(t *testing.T) {
	srv, _ := newTestServer(t)

	// index.html（根路径 + SPA fallback）必须每次回源校验，否则升级后会拿到旧 index
	// 指向已经不存在的 hash 资源 → 白屏
	for _, p := range []string{"/", "/some/spa/route"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(raw), "zfook") {
			t.Fatalf("%s = %d %q", p, resp.StatusCode, raw)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("%s Cache-Control = %q，期望 no-cache", p, cc)
		}
	}

	// assets/ 下是带内容 hash 的产物：长缓存
	resp, err := http.Get(srv.URL + "/assets/a.js")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("assets status = %d", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("assets Cache-Control = %q", cc)
	}

	// 基础安全响应头（静态资源、API、附件都要带）
	for _, p := range []string{"/", "/assets/a.js", "/api/health"} {
		r, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if got := r.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s X-Content-Type-Options = %q", p, got)
		}
		if got := r.Header.Get("Referrer-Policy"); got != "same-origin" {
			t.Fatalf("%s Referrer-Policy = %q", p, got)
		}
	}
}

// 请求体超限统一走 413 too_large（不再是 400 + 英文 "body too large"）。
func TestRequestBodyTooLarge(t *testing.T) {
	srv, _ := newTestServer(t)

	// 建一篇笔记拿到 id（PUT 需要）
	_, out := doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{"dir": "root/inbox", "content": "小笔记\n正文"})
	id, _ := out["id"].(string)
	if id == "" {
		t.Fatalf("create note: %v", out)
	}

	big := bytes.Repeat([]byte("a"), 9<<20) // 9MB，超过 8MB 上限
	body := []byte(`{"content":"` + string(big) + `"}`)
	for _, tc := range []struct{ name, method, url string }{
		{"POST /api/notes", "POST", srv.URL + "/api/notes"},
		{"PUT /api/notes/{id}", "PUT", srv.URL + "/api/notes/" + id},
		{"POST /api/dirs", "POST", srv.URL + "/api/dirs"},
	} {
		resp, raw := doRaw(t, tc.method, tc.url, body, "application/json")
		if resp.StatusCode != http.StatusRequestEntityTooLarge || !bytes.Contains(raw, []byte("too_large")) {
			t.Fatalf("%s 超大请求体 = %d %s（期望 413 too_large）", tc.name, resp.StatusCode, raw)
		}
	}

	// 小体量但非法 JSON 仍然是 400 bad_request
	resp, raw := doRaw(t, "POST", srv.URL+"/api/notes", []byte("{oops"), "application/json")
	if resp.StatusCode != http.StatusBadRequest || !bytes.Contains(raw, []byte("bad_request")) {
		t.Fatalf("非法 JSON = %d %s", resp.StatusCode, raw)
	}
}

// 上传超过 20MB 的合法图片：413 file_too_large（不是「只支持 png/jpg/gif/webp」）。
func TestUploadTooLarge(t *testing.T) {
	srv, _ := newTestServer(t)

	data := make([]byte, 21<<20)
	copy(data, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "big.png")
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	mw.Close()

	resp, err := http.Post(srv.URL+"/api/upload", mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != http.StatusRequestEntityTooLarge || errCode(out) != "file_too_large" {
		t.Fatalf("超大上传 = %d %s（期望 413 file_too_large）", resp.StatusCode, raw)
	}
}

// storeErr 的兜底分支不能把原始错误字符串回给客户端（可能带服务器绝对路径）。
func TestStoreErrHidesInternalDetail(t *testing.T) {
	w := httptest.NewRecorder()
	storeErr(w, store.ErrUploadTooLarge)
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "file_too_large") {
		t.Fatalf("ErrUploadTooLarge 映射 = %d %s", w.Code, w.Body.String())
	}

	w2 := httptest.NewRecorder()
	storeErr(w2, errors.New("open D:\\secret\\notes\\x.md: permission denied"))
	if w2.Code != http.StatusInternalServerError {
		t.Fatalf("未分类错误状态码 = %d", w2.Code)
	}
	if body := w2.Body.String(); !strings.Contains(body, "internal") || strings.Contains(body, "secret") {
		t.Fatalf("未分类错误响应泄露了内部细节：%s", body)
	}
}

func TestDirColorAPI(t *testing.T) {
	srv, _ := newTestServer(t)
	// 建目录
	code, out := doJSON(t, "POST", srv.URL+"/api/dirs", map[string]any{"path": "root/notes/工作/子"})
	if code != 201 {
		t.Fatalf("create dir = %d %v", code, out)
	}
	// PATCH 正常：格式归一
	code, out = doJSON(t, "PATCH", srv.URL+"/api/dirs/root/notes/工作", map[string]any{"color": "#ABC"})
	if code != 200 || out["ok"] != true || out["color"] != "#aabbcc" {
		t.Fatalf("patch color = %d %v", code, out)
	}
	// 递归应用到子树
	code, out = doJSON(t, "PATCH", srv.URL+"/api/dirs/root/notes/工作", map[string]any{"color": "#6FA9A4", "recursive": true})
	if code != 200 || out["color"] != "#6fa9a4" {
		t.Fatalf("patch recursive = %d %v", code, out)
	}
	code, out = doJSON(t, "GET", srv.URL+"/api/tree", nil)
	if code != 200 {
		t.Fatalf("tree = %d %v", code, out)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), `"color":"#6fa9a4"`) {
		t.Fatalf("tree missing color: %s", raw)
	}
	// root 之下的普通目录也可设色
	doJSON(t, "POST", srv.URL+"/api/dirs", map[string]any{"path": "root/inbox"})
	code, out = doJSON(t, "PATCH", srv.URL+"/api/dirs/root/inbox", map[string]any{"color": "#c8a25a"})
	if code != 200 || out["color"] != "#c8a25a" {
		t.Fatalf("root color = %d %v", code, out)
	}
	// 非法颜色 400 invalid_color
	code, out = doJSON(t, "PATCH", srv.URL+"/api/dirs/root/notes/工作", map[string]any{"color": "nope"})
	if code != 400 || errCode(out) != "invalid_color" {
		t.Fatalf("invalid color = %d %v", code, out)
	}
	// 清除
	code, out = doJSON(t, "PATCH", srv.URL+"/api/dirs/root/notes/工作", map[string]any{"color": "", "recursive": true})
	if code != 200 || out["color"] != "" {
		t.Fatalf("clear color = %d %v", code, out)
	}
	// 不存在的目录 404
	code, out = doJSON(t, "PATCH", srv.URL+"/api/dirs/root/notes/不存在", map[string]any{"color": "#123456"})
	if code != 404 {
		t.Fatalf("missing dir color = %d %v", code, out)
	}
}

func TestSearchAPITotalAndSnippet(t *testing.T) {
	srv, _ := newTestServer(t)
	if code, out := doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{
		"dir": "root/inbox", "content": "部署流程梳理\n\n部署之后观察日志，再部署一次。\n",
	}); code != 201 {
		t.Fatalf("create = %d %v", code, out)
	}
	// 2 字短查询：有 snippet <mark> 与 total
	code, out := doJSON(t, "GET", srv.URL+"/api/search?q=%E9%83%A8%E7%BD%B2", nil)
	items, _ := out["items"].([]any)
	total, _ := out["total"].(float64)
	if code != 200 || len(items) != 1 || total != 1 {
		t.Fatalf("search = %d %v", code, out)
	}
	snip, _ := items[0].(map[string]any)["snippet"].(string)
	if !strings.Contains(snip, "<mark>部署</mark>") {
		t.Fatalf("snippet = %q", snip)
	}
	// 特殊字符查询不报错
	code, out = doJSON(t, "GET", srv.URL+"/api/search?q=%22%3C", nil)
	if code != 200 {
		t.Fatalf("weird search = %d %v", code, out)
	}
	if _, ok := out["total"]; !ok {
		t.Fatalf("missing total: %v", out)
	}
}
