package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/tt22yui/zfook/store"
)

// TestRootAPIDefaultsAndProtection：
// - POST /api/notes 不传 dir / 传 "" / 传不存在的 root/... → 落 root，不自动建目录
// - GET /api/notes?dir=root → 按前缀语义即不过滤
// - GET /api/tree → {"root": TreeNode}，不双发 roots
// - 对 root 的改名 / 删除 / 移动 → 400 root_protected
func TestRootAPIDefaultsAndProtection(t *testing.T) {
	srv, st := newTestServer(t)

	for _, dir := range []string{"", "root/已删除目录"} {
		code, out := doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{"dir": dir, "content": "根级正文 " + dir})
		if code != 201 || out["dir"] != store.RootDir {
			t.Fatalf("POST /api/notes dir=%q => %d %v, want root", dir, code, out)
		}
	}
	code, out := doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{"content": "不传 dir 的根级笔记"})
	if code != 201 || out["dir"] != store.RootDir {
		t.Fatalf("POST /api/notes no dir => %d %v, want root", code, out)
	}
	// 未带 root/ 前缀的旧路径是非法路径（400 invalid_dir，不是自动建目录）
	code, out = doJSON(t, "POST", srv.URL+"/api/notes", map[string]any{"dir": "inbox", "content": "旧客户端"})
	if code != 400 || errCode(out) != "invalid_dir" {
		t.Fatalf("POST /api/notes dir=inbox => %d %v, want invalid_dir", code, out)
	}
	// 不自动创建目录
	if dirs := st.AllDirs(); len(dirs) != 1 || dirs[0] != store.RootDir {
		t.Fatalf("POST /api/notes auto-created dirs: %v", dirs)
	}

	// 列表：dir=root 即不过滤，能列出全部根级笔记
	code, out = doJSON(t, "GET", srv.URL+"/api/notes?dir=root", nil)
	items, _ := out["items"].([]any)
	if code != 200 || len(items) != 3 {
		t.Fatalf("GET /api/notes?dir=root => %d %v", code, out)
	}

	// 树：单根形态
	code, out = doJSON(t, "GET", srv.URL+"/api/tree", nil)
	rootNode, _ := out["root"].(map[string]any)
	if code != 200 || rootNode == nil || rootNode["path"] != store.RootDir || out["roots"] != nil {
		t.Fatalf("GET /api/tree = %d %v, want {root: TreeNode}", code, out)
	}
	notes, _ := rootNode["notes"].([]any)
	if len(notes) != 3 {
		t.Fatalf("root.notes = %v, want 3", notes)
	}

	// root 保护：三类写操作统一 400 root_protected
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPut, "/api/dirs/root", map[string]any{"to": "root/改名"}},
		{http.MethodDelete, "/api/dirs/root", nil},
		{http.MethodPost, "/api/dirs/move", map[string]any{"path": "root", "parent": "root/子", "index": 0}},
	} {
		code, out = doJSON(t, tc.method, srv.URL+tc.path, tc.body)
		if code != 400 || errCode(out) != "root_protected" {
			t.Fatalf("%s %s => %d %v, want 400 root_protected", tc.method, tc.path, code, out)
		}
	}
	// 保护不影响根级内容
	code, out = doJSON(t, "GET", srv.URL+"/api/tree", nil)
	rootNode, _ = out["root"].(map[string]any)
	notes, _ = rootNode["notes"].([]any)
	if code != 200 || len(notes) != 3 {
		t.Fatalf("root content changed after protected ops: %v", out)
	}
}

// TestImportToRootWithLegacyTargetDir：targetDir 为空 / "root" / 非法旧值 "inbox" 一律归到 root。
// 散文件进 root/导入，保留目录结构时按相对路径在 root 下建目录。
func TestImportToRootWithLegacyTargetDir(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, target := range []string{"", "root", "inbox"} {
		jv := startJob(t, srv.URL, []importUpload{
			{rel: "散文件.txt", data: []byte("正文 " + target + "\n")},
		}, map[string]string{"targetDir": target, "conflict": "rename", "keepDirs": "1"})
		if jv.Status != "done" || jv.Summary.Imported != 1 {
			t.Fatalf("target=%q job = %+v", target, jv)
		}
		if jv.Options.TargetDir != store.RootDir {
			t.Fatalf("target=%q normalized option = %q, want root", target, jv.Options.TargetDir)
		}
		if len(jv.Results) != 1 || jv.Results[0].Dir != "root/导入" {
			t.Fatalf("target=%q results = %+v, want root/导入", target, jv.Results)
		}
	}
	_, tree := doJSON(t, "GET", srv.URL+"/api/tree", nil)
	rootNode, _ := tree["root"].(map[string]any)
	var dirs []string
	for _, d := range rootNode["dirs"].([]any) {
		dirs = append(dirs, d.(map[string]any)["path"].(string))
	}
	if strings.Join(dirs, ",") != "root/导入" {
		t.Fatalf("tree dirs = %v, want [root/导入]", dirs)
	}
}
