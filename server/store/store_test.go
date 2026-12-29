package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// treeRoots 辅助：v2 的 BuildTree 返回单根 *TreeNode，测试里常用 root.Dirs 作为可见顶层目录列表。
func treeNodeByPath(t *testing.T, list []*TreeNode, path string) *TreeNode {
	t.Helper()
	for _, n := range list {
		if n.Path == path {
			return n
		}
	}
	t.Fatalf("tree node %q not found", path)
	return nil
}

func treeRoots(s *Store, tag, q string) []*TreeNode {
	root := s.BuildTree(tag, q)
	if root == nil {
		return nil
	}
	return root.Dirs
}

func TestFrontMatterRoundTrip(t *testing.T) {
	fm := frontMatter{
		Tags:    []string{"idea", "docker"},
		Created: time.Date(2026, 12, 14, 14, 41, 0, 0, time.FixedZone("CST", 8*3600)),
		Updated: time.Date(2026, 12, 14, 14, 45, 12, 0, time.FixedZone("CST", 8*3600)),
	}
	body := "第一行是标题\n\n正文 **加粗**。\n"
	raw := fm.serialize(body)
	got, gotBody := splitFrontMatter(raw)
	if !got.HasFM {
		t.Fatal("expected front matter")
	}
	if strings.Join(got.Tags, ",") != "idea,docker" {
		t.Fatalf("tags = %v", got.Tags)
	}
	if !got.Created.Equal(fm.Created) || !got.Updated.Equal(fm.Updated) {
		t.Fatalf("times mismatch: %v %v", got.Created, got.Updated)
	}
	if gotBody != body {
		t.Fatalf("body changed:\n%q\n%q", gotBody, body)
	}
}

func TestSplitFrontMatterTolerant(t *testing.T) {
	// 没有 front matter 的文件也能读
	fm, body := splitFrontMatter("纯正文\n第二行")
	if fm.HasFM || body != "纯正文\n第二行" {
		t.Fatalf("plain file parsed wrong: %+v %q", fm, body)
	}
	// 容忍 deleted 字段
	raw := "---\ntags: [a]\nupdated: 2026-12-14T14:45:12+08:00\ndeleted: 2026-12-10T10:00:00+08:00\n---\n正文"
	fm, body = splitFrontMatter(raw)
	if fm.DeletedAt == nil || body != "正文" {
		t.Fatalf("deleted parse wrong: %+v %q", fm, body)
	}
}

func TestTitleAndTags(t *testing.T) {
	cases := map[string]string{
		"":                    "无标题",
		"   \n\n  ":           "无标题",
		"**加粗的首行** 和 `code`":  "加粗的首行 和 code",
		"# 标题\n正文":            "标题",
		"> 引用首行":              "引用首行",
		"- 列表首行":              "列表首行",
		"- [ ] 任务首行":          "任务首行",
		"- [x] 已完成任务":         "已完成任务",
		"1. [ ] 有序任务":         "有序任务",
		"1. 有序首行":             "有序首行",
		"[链接](http://x) 首行":   "链接 首行",
		"\n\n  第二行才是标题  \n后面": "第二行才是标题",
	}
	for in, want := range cases {
		if got := TitleOf(in); got != want {
			t.Errorf("TitleOf(%q) = %q, want %q", in, got, want)
		}
	}
	tags := ExtractTags("正文 #go #标签 和 #go\n行尾 #另一个", []string{"fm", "go"})
	want := []string{"fm", "go", "标签", "另一个"}
	if strings.Join(tags, ",") != strings.Join(want, ",") {
		t.Fatalf("tags = %v, want %v", tags, want)
	}
}

func TestSnowID(t *testing.T) {
	var g snowGenerator
	ids := make([]string, 0, 200)
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id := g.next()
		if !isSnowID(id) {
			t.Fatalf("invalid snow id: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate snow id: %q", id)
		}
		seen[id] = true
		if len(ids) > 0 && id < ids[len(ids)-1] {
			t.Fatalf("ids not increasing: %q < %q", id, ids[len(ids)-1])
		}
		ids = append(ids, id)
	}
	for _, bad := range []string{"", "notes/a.md", "abc", "ABCD", "ab/cd", "zzzzzzzzzzzzzzzzzz"} {
		if isSnowID(bad) {
			t.Fatalf("should reject %q", bad)
		}
	}
}

func TestNoteCRUDAndIndex(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/notes/技术"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNote("root/notes/技术", "中文搜索测试\n\n正文含关键词：降维打击。 #测试", []string{"demo"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !isSnowID(n.ID) || n.Dir != "root/notes/技术" {
		t.Fatalf("id=%q dir=%q", n.ID, n.Dir)
	}
	// 磁盘上只有扁平文件：/data/notes/<id>.md，front matter 含 title 但不含 folder
	p := filepath.Join(s.Root, NotesDirName, n.ID+".md")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if !strings.Contains(string(raw), "title: 中文搜索测试\n") || strings.Contains(string(raw), "folder") {
		t.Fatalf("front matter title missing or unexpected folder:\n%s", raw)
	}
	if !strings.Contains(string(raw), "tags: [demo, 测试]") {
		t.Fatalf("front matter tags missing:\n%s", raw)
	}
	// 不应存在真实的目录层级
	if _, err := os.Stat(filepath.Join(s.Root, "notes", "技术")); !os.IsNotExist(err) {
		t.Fatalf("root/notes/技术 must not be a real dir")
	}

	got, err := s.ReadNote(n.ID)
	if err != nil || got.Content != n.Content || got.Dir != "root/notes/技术" {
		t.Fatalf("read back: %v %+v", err, got)
	}

	// 空笔记拒绝落盘
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNote("root/inbox", "   \n ", nil); err != ErrEmptyNote {
		t.Fatalf("empty note err = %v", err)
	}

	// 更新保留 created 与目录，刷新 updated
	created := got.Created
	upd, err := s.UpdateNote(n.ID, "改过的标题\n\n新的正文 降维打击", nil, nil)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if !upd.Created.Equal(created) || upd.Dir != "root/notes/技术" {
		t.Fatalf("created/dir changed: %+v", upd)
	}
	if upd.Updated.Before(created) {
		t.Fatalf("updated not refreshed")
	}
	if !strings.Contains(upd.Content, "新的正文") {
		t.Fatalf("content not saved: %q", upd.Content)
	}

	// FTS 中文检索
	hits, err := s.Search("降维打击", 10)
	if err != nil || len(hits) != 1 || hits[0].ID != n.ID || hits[0].Dir != "root/notes/技术" {
		t.Fatalf("search hits = %+v, err=%v", hits, err)
	}
	// 短查询走 LIKE 兜底
	hits, err = s.Search("标题", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("short search hits = %+v, err=%v", hits, err)
	}

	// 删掉 .index.db 重启后仍能搜到
	if err := s.Reindex(); err != nil {
		t.Fatalf("reindex: %v", err)
	}
	hits, _ = s.Search("降维打击", 10)
	if len(hits) != 1 {
		t.Fatalf("reindex lost note")
	}

	// 树与标签
	roots := treeRoots(s, "", "")
	rootNotes := treeNodeByPath(t, roots, "root/notes")
	if len(roots) != 2 || treeNodeByPath(t, roots, "root/inbox") == nil {
		t.Fatalf("roots = %+v", roots)
	}
	if rootNotes.Count != 1 || len(rootNotes.Dirs) != 1 || rootNotes.Dirs[0].Path != "root/notes/技术" {
		t.Fatalf("notes tree = %+v", rootNotes)
	}
	// 旧正文里的 #测试 在新正文里被删掉了：标签同步移除；手动传的 demo 保留
	if len(upd.Tags) != 1 || upd.Tags[0] != "demo" {
		t.Fatalf("updated tags = %v, want [demo]", upd.Tags)
	}
	tags := s.Tags()
	if len(tags) != 1 || tags[0].Tag != "demo" || tags[0].Count != 1 {
		t.Fatalf("tags = %+v", tags)
	}
}

func TestInlineTagRemovalSyncs(t *testing.T) {
	s := newTestStore(t)

	// 正文里的 #gone #keep + 手动标签 manual
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNote("root/inbox", "标题 #gone #keep\n正文", []string{"manual"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if strings.Join(n.Tags, ",") != "manual,gone,keep" {
		t.Fatalf("created tags = %v", n.Tags)
	}

	// 模拟前端：删掉正文里的 #gone，但客户端仍把旧标签数组整体传回来
	upd, err := s.UpdateNote(n.ID, "标题 #keep\n正文", []string{"manual", "gone", "keep"}, nil)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if strings.Join(upd.Tags, ",") != "manual,keep" {
		t.Fatalf("tags after removing #gone = %v, want [manual keep]", upd.Tags)
	}
	// front matter 里也同步删掉，不再粘住
	raw, err := os.ReadFile(filepath.Join(s.Root, NotesDirName, n.ID+".md"))
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if strings.Contains(string(raw), "gone") {
		t.Fatalf("front matter still has gone:\n%s", raw)
	}

	// tags == nil（只改正文）时，删掉正文里的 #keep 同样同步移除；manual 保留
	upd, err = s.UpdateNote(n.ID, "标题\n正文", nil, nil)
	if err != nil {
		t.Fatalf("update nil tags: %v", err)
	}
	if strings.Join(upd.Tags, ",") != "manual" {
		t.Fatalf("tags after removing #keep = %v, want [manual]", upd.Tags)
	}

	// 手动标签不受影响：显式传 [] 仍可清空
	upd, err = s.UpdateNote(n.ID, "标题\n正文", []string{}, nil)
	if err != nil {
		t.Fatalf("update clear tags: %v", err)
	}
	if len(upd.Tags) != 0 {
		t.Fatalf("tags after clear = %v, want empty", upd.Tags)
	}
}

func TestTrashLifecycle(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/notes/架构"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/notes/架构"); err != nil {
		t.Fatal(err)
	}
	n, _ := s.CreateNote("root/notes/架构", "待删除笔记\n正文", nil)

	if _, err := s.DeleteNote(n.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.ReadNote(n.ID); err != ErrNotFound {
		t.Fatalf("note still readable after delete: %v", err)
	}
	// 原文件进了 .trash/<id>.md 且记了 deleted
	trashFile := filepath.Join(s.Root, TrashDirName, n.ID+".md")
	raw, err := os.ReadFile(trashFile)
	if err != nil || !strings.Contains(string(raw), "deleted:") {
		t.Fatalf("trash file = %s, err=%v", raw, err)
	}
	// 搜索不再命中
	if hits, _ := s.Search("待删除笔记", 10); len(hits) != 0 {
		t.Fatalf("deleted note still searchable")
	}

	list, err := s.ListTrash()
	if err != nil || len(list) != 1 || list[0].ID != n.ID || list[0].Dir != "root/notes/架构" {
		t.Fatalf("trash list = %+v, err=%v", list, err)
	}
	if DaysLeft(list[0].DeletedAt) != 30 {
		t.Fatalf("daysLeft = %d", DaysLeft(list[0].DeletedAt))
	}

	// 恢复：回到原目录
	restored, err := s.RestoreTrash(n.ID)
	if err != nil || restored.DeletedAt != nil || restored.Dir != "root/notes/架构" {
		t.Fatalf("restore: %v %+v", err, restored)
	}
	if _, err := s.ReadNote(n.ID); err != nil {
		t.Fatalf("restored note unreadable: %v", err)
	}
	// 再删并彻底删除
	if _, err := s.DeleteNote(n.ID); err != nil {
		t.Fatalf("delete2: %v", err)
	}
	if err := s.DestroyTrash(n.ID); err != nil {
		t.Fatalf("destroy: %v", err)
	}
	if list, _ := s.ListTrash(); len(list) != 0 {
		t.Fatalf("trash not empty after destroy")
	}
}

func TestRestoreToOriginalPosition(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	a, _ := s.CreateNote("root/inbox", "A", nil)
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	b, _ := s.CreateNote("root/inbox", "B", nil)
	// 新笔记在顶部：顺序 [b, a]
	if _, err := s.DeleteNote(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreTrash(a.ID); err != nil {
		t.Fatal(err)
	}
	tree := treeRoots(s, "", "")
	ids := make([]string, 0)
	for _, m := range tree[0].Notes {
		ids = append(ids, m.ID)
	}
	if len(ids) != 2 || ids[0] != b.ID || ids[1] != a.ID {
		t.Fatalf("restore position = %v, want [%s %s]", ids, b.ID, a.ID)
	}
}

func TestPurgeExpiredTrash(t *testing.T) {
	dir := t.TempDir()
	oldID, freshID := "aaaa1111", "bbbb2222"
	if err := os.MkdirAll(filepath.Join(dir, TrashDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().AddDate(0, 0, -31)
	fm := frontMatter{Tags: []string{}, Created: old, Updated: old, DeletedAt: &old}
	oldFile := filepath.Join(dir, TrashDirName, oldID+".md")
	if err := writeAtomic(oldFile, []byte(fm.serialize("过期笔记"))); err != nil {
		t.Fatal(err)
	}
	fresh := time.Now().AddDate(0, 0, -5)
	fm2 := frontMatter{Tags: []string{}, Created: fresh, Updated: fresh, DeletedAt: &fresh}
	freshFile := filepath.Join(dir, TrashDirName, freshID+".md")
	if err := writeAtomic(freshFile, []byte(fm2.serialize("未过期"))); err != nil {
		t.Fatal(err)
	}

	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expired trash file should be removed")
	}
	if _, err := os.Stat(freshFile); err != nil {
		t.Fatalf("fresh trash file should stay")
	}
	list, _ := s.ListTrash()
	if len(list) != 1 || list[0].ID != freshID {
		t.Fatalf("trash list = %+v", list)
	}
}

func TestMoveNoteAndDirs(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/notes/产品/规划"); err != nil {
		t.Fatalf("create dir: %v", err)
	}
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	n, _ := s.CreateNote("root/inbox", "要移动的笔记\n正文", nil)
	moved, err := s.MoveNote(n.ID, "root/notes/产品/规划", 0)
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	if moved.ID != n.ID || moved.Dir != "root/notes/产品/规划" {
		t.Fatalf("moved = %+v", moved)
	}
	// 文件仍在扁平目录，移动不改磁盘文件
	if _, err := os.Stat(filepath.Join(s.Root, NotesDirName, n.ID+".md")); err != nil {
		t.Fatalf("flat file should stay in place: %v", err)
	}
	if hits, _ := s.Search("要移动的笔记", 10); len(hits) != 1 || hits[0].Dir != "root/notes/产品/规划" {
		t.Fatalf("index dir not updated after move: %+v", hits)
	}
	// 非法路径拒绝
	if _, err := s.CreateNote("../evil", "x", nil); err == nil {
		t.Fatalf("path traversal must be rejected")
	}
	if _, err := s.ReadNote("notes/../evil.md"); err == nil {
		t.Fatalf("traversal id must be rejected")
	}
	if _, err := s.ReadNote("note-does-not-exist"); err == nil {
		t.Fatalf("bad id must be rejected")
	}
}

func TestNoteOrderingAndCustomSort(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/notes/d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	a, _ := s.CreateNote("root/inbox", "A", nil)
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	b, _ := s.CreateNote("root/inbox", "B", nil)
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	c, _ := s.CreateNote("root/inbox", "C", nil)
	// 新笔记落顶部：[c, b, a]
	idsOf := func(dir string) []string {
		roots := treeRoots(s, "", "")
		for _, r := range roots {
			if r.Path == dir {
				out := make([]string, 0, len(r.Notes))
				for _, m := range r.Notes {
					out = append(out, m.ID)
				}
				return out
			}
		}
		return nil
	}
	if got := idsOf("root/inbox"); strings.Join(got, ",") != strings.Join([]string{c.ID, b.ID, a.ID}, ",") {
		t.Fatalf("inbox order = %v", got)
	}
	// 同目录重排：把 a 拖到顶部
	if _, err := s.MoveNote(a.ID, "root/inbox", 0); err != nil {
		t.Fatal(err)
	}
	if got := idsOf("root/inbox"); strings.Join(got, ",") != strings.Join([]string{a.ID, c.ID, b.ID}, ",") {
		t.Fatalf("after reorder inbox = %v", got)
	}
	// 跨目录移动：b 移到 notes/d1 顶部
	if _, err := s.MoveNote(b.ID, "root/notes/d1", 0); err != nil {
		t.Fatal(err)
	}
	if got := idsOf("root/inbox"); strings.Join(got, ",") != strings.Join([]string{a.ID, c.ID}, ",") {
		t.Fatalf("after cross move inbox = %v", got)
	}
	// 重建（重启）后顺序保持
	if err := s.saveManifestLocked(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(s.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	roots := treeRoots(s2, "", "")
	var order []string
	for _, m := range treeNodeByPath(t, roots, "root/inbox").Notes {
		order = append(order, m.ID)
	}
	if strings.Join(order, ",") != strings.Join([]string{a.ID, c.ID}, ",") {
		t.Fatalf("order lost after reopen: %v", order)
	}
}

func TestDirMoveRenameOrder(t *testing.T) {
	s := newTestStore(t)
	for _, d := range []string{"root/notes/a", "root/notes/b", "root/notes/c"} {
		if _, err := s.CreateDir(d); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateDir("root/notes/c"); err != nil {
		t.Fatal(err)
	}
	n, _ := s.CreateNote("root/notes/c", "C 目录里的笔记", nil)

	// 同父重排：把 c 移到 notes 顶部
	if _, err := s.MoveDir("root/notes/c", "root/notes", 0); err != nil {
		t.Fatal(err)
	}
	if got := s.AllDirs(); len(got) < 4 || got[2] != "root/notes/c" {
		t.Fatalf("dir order = %v", got)
	}
	// 跨父移动：notes/c → notes/a/c，笔记 id 不变、Dir 变为 notes/a/c
	newPath, err := s.MoveDir("root/notes/c", "root/notes/a", 0)
	if err != nil {
		t.Fatal(err)
	}
	if newPath != "root/notes/a/c" {
		t.Fatalf("newPath = %q", newPath)
	}
	got, err := s.ReadNote(n.ID)
	if err != nil || got.Dir != "root/notes/a/c" {
		t.Fatalf("note dir after dir move = %+v err=%v", got, err)
	}
	// 重命名目录
	renamed, err := s.RenameDir("root/notes/a", "root/notes/x")
	if err != nil || renamed != "root/notes/x" {
		t.Fatalf("rename = %q err=%v", renamed, err)
	}
	got, _ = s.ReadNote(n.ID)
	if got.Dir != "root/notes/x/c" {
		t.Fatalf("dir after rename = %q", got.Dir)
	}
	// 不能移动到自己的子树
	if _, err := s.MoveDir("root/notes/x", "root/notes/x/c", 0); err == nil {
		t.Fatalf("move into own subtree must fail")
	}
	// 清理空目录不误删笔记
	if roots := treeRoots(s, "", ""); treeNodeByPath(t, roots, "root/notes").Count != 1 {
		t.Fatalf("notes tree count = %d", treeNodeByPath(t, roots, "root/notes").Count)
	}
}

func TestTitleBarRules(t *testing.T) {
	s := newTestStore(t)
	long := strings.Repeat("一二三四五六七八九十", 4) // 40 个字符
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNote("root/inbox", "# "+long+"\n\n正文", nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	want30 := string([]rune(long)[:30])
	if n.Title != want30 || len([]rune(n.Title)) != TitleMaxRunes {
		t.Fatalf("derived title = %q，期望前 30 字 %q", n.Title, want30)
	}
	got, err := s.ReadNote(n.ID)
	if err != nil || got.Title != want30 {
		t.Fatalf("read title = %q err=%v", got.Title, err)
	}
	// 列表 / 搜索用同一标题
	roots := treeRoots(s, "", "")
	if roots[0].Notes[0].Title != want30 {
		t.Fatalf("meta title = %q", roots[0].Notes[0].Title)
	}

	// 手填标题优先，不被正文覆盖
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	custom, err := s.CreateNote("root/inbox", "正文首行\n", nil, "手写标题")
	if err != nil || custom.Title != "手写标题" {
		t.Fatalf("custom title = %+v err=%v", custom, err)
	}
	newTitle := "  改过的标题  "
	upd, err := s.UpdateNote(custom.ID, "正文改了\n", nil, &newTitle)
	if err != nil || upd.Title != "改过的标题" {
		t.Fatalf("update custom title = %q err=%v", upd.Title, err)
	}
	raw, _ := os.ReadFile(filepath.Join(s.Root, NotesDirName, custom.ID+".md"))
	if !strings.Contains(string(raw), "title: 改过的标题\n") {
		t.Fatalf("title not persisted in front matter:\n%s", raw)
	}

	// 清空标题保存 → 从新正文首行前 30 字回填
	empty := "   "
	upd2, err := s.UpdateNote(custom.ID, "## 新的首行内容\n\n正文\n", nil, &empty)
	if err != nil || upd2.Title != "新的首行内容" {
		t.Fatalf("fallback on empty title = %q err=%v", upd2.Title, err)
	}

	// 旧笔记（磁盘上没有 title 行）：读取时派生，首次保存写回 front matter
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	old, err := s.CreateNote("root/inbox", "旧笔记首行标题\n\n旧正文\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(s.Root, NotesDirName, old.ID+".md")
	oldRaw, _ := os.ReadFile(oldPath)
	stripped := strings.ReplaceAll(string(oldRaw), "title: 旧笔记首行标题\n", "")
	_ = os.WriteFile(oldPath, []byte(stripped), 0o644)
	legacy, err := s.ReadNote(old.ID)
	if err != nil || legacy.Title != "旧笔记首行标题" {
		t.Fatalf("legacy read title = %q err=%v", legacy.Title, err)
	}
	saved, err := s.UpdateNote(old.ID, "旧笔记首行标题\n\n旧正文改了\n", nil, nil)
	if err != nil || saved.Title != "旧笔记首行标题" {
		t.Fatalf("legacy save title = %q err=%v", saved.Title, err)
	}
	savedRaw, _ := os.ReadFile(oldPath)
	if !strings.Contains(string(savedRaw), "title: 旧笔记首行标题\n") {
		t.Fatalf("legacy title not written back:\n%s", savedRaw)
	}
}

func TestDeleteDirTreeToTrash(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/notes/empty"); err != nil {
		t.Fatal(err)
	}
	if cnt, err := s.DeleteDir("root/notes/empty"); err != nil || cnt != 0 {
		t.Fatalf("delete empty dir = (%d, %v)", cnt, err)
	}
	if _, err := s.DeleteDir("root/notes/empty"); err != ErrNotFound {
		t.Fatalf("delete again err = %v，期望 ErrNotFound", err)
	}

	// 目录树：notes/项目 有直属笔记，子目录 notes/项目/子 有笔记；notes/其它 不受影响
	if _, err := s.CreateDir("root/notes/项目/子"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/notes/项目"); err != nil {
		t.Fatal(err)
	}
	n1, err := s.CreateNote("root/notes/项目", "直属笔记正文", nil, "直属")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/notes/项目/子"); err != nil {
		t.Fatal(err)
	}
	n2, err := s.CreateNote("root/notes/项目/子", "子目录笔记正文", nil, "子")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/notes/其它"); err != nil {
		t.Fatal(err)
	}
	n3, err := s.CreateNote("root/notes/其它", "别的目录正文", nil, "其它")
	if err != nil {
		t.Fatal(err)
	}
	// 删除整棵子树：两篇笔记都进回收站
	cnt, err := s.DeleteDir("root/notes/项目")
	if err != nil || cnt != 2 {
		t.Fatalf("DeleteDir = (%d, %v), want 2", cnt, err)
	}
	for _, p := range []string{"root/notes/项目", "root/notes/项目/子"} {
		if _, ok := s.mf.Folders[p]; ok {
			t.Fatalf("folder %q still exists after delete", p)
		}
	}
	if _, err := s.ReadNote(n1.ID); err == nil {
		t.Fatal("note in deleted dir still readable")
	}
	if _, err := s.ReadNote(n2.ID); err == nil {
		t.Fatal("nested note still readable")
	}
	if _, err := s.ReadNote(n3.ID); err != nil {
		t.Fatalf("unrelated note lost: %v", err)
	}
	for _, id := range []string{n1.ID, n2.ID} {
		if _, err := os.Stat(s.trashPath(id)); err != nil {
			t.Fatalf("trash file missing for %s: %v", id, err)
		}
		if _, err := os.Stat(s.notePath(id)); !os.IsNotExist(err) {
			t.Fatalf("source file still present for %s", id)
		}
	}
	// 回收站记录原目录
	trash, err := s.ListTrash()
	if err != nil || len(trash) != 2 {
		t.Fatalf("trash = %+v, err = %v", trash, err)
	}
	dirs := map[string]string{}
	for _, m := range trash {
		dirs[m.ID] = m.Dir
	}
	if dirs[n1.ID] != "root/notes/项目" || dirs[n2.ID] != "root/notes/项目/子" {
		t.Fatalf("trash dirs = %+v", dirs)
	}
	// 搜索索引同步移除
	if hits, _ := s.Search("直属笔记正文", 5); len(hits) != 0 {
		t.Fatalf("deleted note still searchable: %+v", hits)
	}
	// 恢复：原目录已不存在 → 回到 root 顶部，索引恢复
	r, err := s.RestoreTrash(n2.ID)
	if err != nil || r.Dir != RootDir {
		t.Fatalf("restore = %+v, err = %v", r, err)
	}
	if _, err := s.ReadNote(n2.ID); err != nil {
		t.Fatalf("restored note unreadable: %v", err)
	}
	if hits, _ := s.Search("子目录笔记正文", 5); len(hits) == 0 || hits[0].ID != n2.ID {
		t.Fatalf("restored note not searchable: %+v", hits)
	}
	// 根目录与非法路径拒绝
	for _, p := range []string{"inbox", "notes", "../evil", ""} {
		if _, err := s.DeleteDir(p); !errors.Is(err, ErrInvalidDir) {
			t.Fatalf("DeleteDir(%q) err = %v，期望 ErrInvalidDir", p, err)
		}
	}
	if _, err := s.DeleteDir(RootDir); !errors.Is(err, ErrRootProtected) {
		t.Fatalf("DeleteDir(root) err = %v，期望 ErrRootProtected", err)
	}
}

func TestMigrationFromLegacyLayout(t *testing.T) {
	dir := t.TempDir()
	writeFile := func(rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		fm := frontMatter{Tags: []string{"old"}, Created: time.Now(), Updated: time.Now()}
		if err := os.WriteFile(p, []byte(fm.serialize(content)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("inbox/2026-12-14-1000-aaaa.md", "收件箱里的笔记")
	writeFile("notes/技术/架构/2026-12-14-1001-bbbb.md", "架构笔记\n\n正文 #架构")
	writeFile("notes/2026-12-14-1002-cccc.md", "notes 根下的笔记")
	del := time.Now().AddDate(0, 0, -2)
	fmDel := frontMatter{Tags: []string{}, Created: del, Updated: del, DeletedAt: &del}
	if err := os.MkdirAll(filepath.Join(dir, TrashDirName, "notes", "技术"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, TrashDirName, "notes", "技术", "2026-12-14-1003-dddd.md"),
		[]byte(fmDel.serialize("旧回收站笔记")), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("open with legacy data: %v", err)
	}
	defer s.Close()

	// dirs.json 生成
	if _, err := os.Stat(filepath.Join(dir, DirsFileName)); err != nil {
		t.Fatalf("dirs.json not created: %v", err)
	}
	// 旧目录清掉
	if _, err := os.Stat(filepath.Join(dir, "inbox")); !os.IsNotExist(err) {
		t.Fatalf("legacy inbox dir should be removed")
	}
	if _, err := os.Stat(filepath.Join(dir, "notes", "技术")); !os.IsNotExist(err) {
		t.Fatalf("legacy notes/技术 dir should be removed")
	}
	// 三篇笔记都变成扁平雪花 ID，且目录归属保留
	all := s.AllNoteMeta()
	if len(all) != 3 {
		t.Fatalf("migrated notes = %d: %+v", len(all), all)
	}
	byTitle := map[string]NoteMeta{}
	for _, m := range all {
		byTitle[m.Title] = m
		if !isSnowID(m.ID) {
			t.Fatalf("bad migrated id %q", m.ID)
		}
		if _, err := os.Stat(filepath.Join(dir, NotesDirName, m.ID+".md")); err != nil {
			t.Fatalf("flat file missing for %s: %v", m.ID, err)
		}
	}
	if byTitle["收件箱里的笔记"].Dir != "root/inbox" {
		t.Fatalf("inbox note dir = %q", byTitle["收件箱里的笔记"].Dir)
	}
	if byTitle["架构笔记"].Dir != "root/notes/技术/架构" {
		t.Fatalf("nested note dir = %q", byTitle["架构笔记"].Dir)
	}
	if byTitle["notes 根下的笔记"].Dir != "root/notes" {
		t.Fatalf("root note dir = %q", byTitle["notes 根下的笔记"].Dir)
	}
	// 树结构：root 节点包住所有顶层目录
	rootNode := s.BuildTree("", "")
	notesDir := treeNodeByPath(t, rootNode.Dirs, "root/notes")
	if rootNode.Count != 3 || notesDir.Count != 2 || len(notesDir.Dirs) == 0 {
		t.Fatalf("tree after migration = %+v", rootNode)
	}
	// 旧回收站笔记迁移并保留原目录
	trash, err := s.ListTrash()
	if err != nil || len(trash) != 1 || trash[0].Dir != "root/notes/技术" {
		t.Fatalf("trash after migration = %+v err=%v", trash, err)
	}
	// 搜索可命中迁移后的笔记
	if hits, _ := s.Search("架构笔记", 10); len(hits) != 1 {
		t.Fatalf("search after migration = %+v", hits)
	}
}

func TestManifestReconcileSelfHeal(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/notes/工作"); err != nil {
		t.Fatal(err)
	}
	n1, _ := s.CreateNote("root/notes/工作", "要留在工作目录的", nil)
	if _, err := s.CreateDir("root/notes/工作"); err != nil {
		t.Fatal(err)
	}
	n2, _ := s.CreateNote("root/notes/工作", "清单里被弄丢的", nil)
	s.Close()

	// 模拟 dirs.json 错位：把 n2 从目录清单里删掉，同时保留目录本身
	mfPath := filepath.Join(dir, DirsFileName)
	raw, err := os.ReadFile(mfPath)
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m.Folders["root/notes/工作"].Notes = []string{n1.ID}
	out, _ := json.MarshalIndent(&m, "", "  ")
	if err := os.WriteFile(mfPath, out, 0o644); err != nil {
		t.Fatal(err)
	}

	// 重新打开：孤儿笔记不应消失，回到 root 顶部
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	all := s2.AllNoteMeta()
	if len(all) != 2 {
		t.Fatalf("reconcile lost notes: %+v", all)
	}
	rootNode := s2.BuildTree("", "")
	if len(rootNode.Notes) != 1 || rootNode.Notes[0].ID != n2.ID {
		t.Fatalf("orphan should be in root, got %+v", rootNode.Notes)
	}
	// dirs.json 已被回写修复
	raw, _ = os.ReadFile(mfPath)
	if !strings.Contains(string(raw), n2.ID) {
		t.Fatalf("manifest not repaired")
	}
	// 损坏的 dirs.json 也能按笔记重建
	if err := os.WriteFile(mfPath, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	s2.Close()
	s3, err := Open(dir)
	if err != nil {
		t.Fatalf("open with corrupt manifest: %v", err)
	}
	defer s3.Close()
	if all := s3.AllNoteMeta(); len(all) != 2 {
		t.Fatalf("notes lost after corrupt manifest: %+v", all)
	}
	rootNode = s3.BuildTree("", "")
	if rootNode.Count != 2 {
		t.Fatalf("rebuilt tree root count = %d", rootNode.Count)
	}

	// 损坏的原文件必须留一份备份：目录层级 / 排序 / 回收站归属只在 dirs.json 里，
	// 覆盖掉就永远找不回来，至少得让人能手抄回来。
	backups, _ := filepath.Glob(mfPath + ".corrupt-*")
	if len(backups) != 1 {
		t.Fatalf("dirs.json 损坏后应保留一份备份，实际 %v", backups)
	}
	if got, err := os.ReadFile(backups[0]); err != nil || string(got) != "{broken" {
		t.Fatalf("备份内容不对: %q err=%v", got, err)
	}
}

func TestUIAndUpload(t *testing.T) {
	s := newTestStore(t)
	if b, err := s.ReadUI(); err != nil || string(b) != "{}" {
		t.Fatalf("default ui = %q, err=%v", b, err)
	}
	if err := s.WriteUI([]byte(`{"theme":"light","autosaveMin":10}`)); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.ReadUI(); !strings.Contains(string(b), `"light"`) {
		t.Fatalf("ui not persisted: %s", b)
	}
	// 1x1 PNG
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0}
	url, err := s.SaveUpload("shot.png", png)
	if err != nil || !strings.HasPrefix(url, "/attachments/") || !strings.HasSuffix(url, ".png") {
		t.Fatalf("upload url = %q, err=%v", url, err)
	}
	if _, err := s.SaveUpload("x.exe", []byte("plain text")); err == nil {
		t.Fatalf("non-image upload must be rejected")
	}
	// 超过 20MB 的合法图片：要和「格式不支持」区分开，返回 ErrUploadTooLarge
	big := make([]byte, maxUploadBytes+1)
	copy(big, png)
	if _, err := s.SaveUpload("big.png", big); !errors.Is(err, ErrUploadTooLarge) {
		t.Fatalf("oversize upload err = %v，期望 ErrUploadTooLarge", err)
	}
}

// TestIndexMtimeMatchesDisk 索引里记的 mtime 必须等于磁盘文件的 mtime。
// 之前写的是写入前内存里的 time.Now()，比文件 mtime 早几毫秒，导致每次启动
// syncIndexLocked 都判定「mtime 变了」而把所有笔记全量重建一遍。
func TestIndexMtimeMatchesDisk(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNote("root/inbox", "第一篇\n\n正文", nil)
	if err != nil {
		t.Fatal(err)
	}
	notePath := filepath.Join(dir, NotesDirName, n.ID+".md")
	info, err := os.Stat(notePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.idx.indexedMtimes()[n.ID]; got != info.ModTime().UnixNano() {
		t.Fatalf("CreateNote 后索引 mtime = %d，磁盘 mtime = %d（应相等）", got, info.ModTime().UnixNano())
	}

	if _, err := s.UpdateNote(n.ID, "改过\n\n正文", nil, nil); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(notePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.idx.indexedMtimes()[n.ID]; got != info.ModTime().UnixNano() {
		t.Fatalf("UpdateNote 后索引 mtime = %d，磁盘 mtime = %d（应相等）", got, info.ModTime().UnixNano())
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// 重新打开：对账之后索引里依然等于磁盘 mtime（说明不需要靠重建来「追上」）
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	info, err = os.Stat(notePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.idx.indexedMtimes()[n.ID]; got != info.ModTime().UnixNano() {
		t.Fatalf("重新打开后索引 mtime = %d，磁盘 mtime = %d（应相等）", got, info.ModTime().UnixNano())
	}
	if hits, err := s2.Search("改过", 5); err != nil || len(hits) != 1 {
		t.Fatalf("重开后可搜索: hits=%v err=%v", hits, err)
	}
}

// TestTrashJanitorPurgesExpired 后台定时清理：不重启进程也能把到期的回收站笔记删掉。
func TestTrashJanitorPurgesExpired(t *testing.T) {
	dir := t.TempDir()
	oldInterval := janitorInterval
	janitorInterval = 20 * time.Millisecond
	defer func() { janitorInterval = oldInterval }()

	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNote("root/inbox", "到期该清理的笔记", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteNote(n.ID); err != nil {
		t.Fatal(err)
	}

	// 把回收站文件里的 deleted 时间改成 31 天前，等后台 janitor 自己来清
	p := filepath.Join(dir, TrashDirName, n.ID+".md")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-(TrashKeepDays + 1) * 24 * time.Hour).Format(time.RFC3339)
	patched := regexp.MustCompile(`(?m)^deleted: .*$`).ReplaceAllString(string(raw), "deleted: "+oldTime)
	if patched == string(raw) {
		t.Fatalf("回收站文件里没有 deleted 字段：%q", raw)
	}
	if err := os.WriteFile(p, []byte(patched), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("过期回收站文件没被后台清理删掉")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// manifest 里的回收站条目也要一起清掉，否则 ListTrash / 恢复会看到幽灵条目
	s.mu.RLock()
	_, still := s.mf.Trash[n.ID]
	s.mu.RUnlock()
	if still {
		t.Fatalf("manifest 里的回收站条目没被清掉")
	}
	if items, err := s.ListTrash(); err != nil || len(items) != 0 {
		t.Fatalf("清理后回收站应为空: items=%v err=%v", items, err)
	}
}

// TestTagSanitizeKeepsFrontMatterIntact 非法标签（换行 / 逗号 / 方括号）不能把
// front matter 写坏——写坏的话下次读取会在「---」处提前闭合，正文被截断。
func TestTagSanitizeKeepsFrontMatterIntact(t *testing.T) {
	s := newTestStore(t)
	body := "标题行\n\n正文 #正常标签 结尾"
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNote("root/inbox", body, nil)
	if err != nil {
		t.Fatal(err)
	}
	bad := []string{"a\n---\nb", "带,逗号", "带[方括号]", "#带井号", "   ", "带\t制表符", "正常标签"}
	up, err := s.UpdateNote(n.ID, body, bad, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(up.Tags) == 0 {
		t.Fatalf("标签被清空了：%v", up.Tags)
	}
	for _, tag := range up.Tags {
		if tag == "" || strings.ContainsAny(tag, "\r\n\t,[]") || strings.HasPrefix(tag, "#") {
			t.Fatalf("标签没被清洗干净：%q", tag)
		}
	}
	// 关键：正文必须原封不动
	got, err := s.ReadNote(n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != body {
		t.Fatalf("正文被 front matter 污染：%q，期望 %q", got.Content, body)
	}
	raw, err := os.ReadFile(filepath.Join(s.Root, NotesDirName, n.ID+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), "\n---\n") != 1 {
		t.Fatalf("front matter 结构被破坏：%q", raw)
	}
}

func TestDirColorNormalizeAndSet(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/notes/工作/子"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/notes/其他"); err != nil {
		t.Fatal(err)
	}

	// 格式校验与归一
	if got, err := NormalizeDirColor(" #ABC "); err != nil || got != "#aabbcc" {
		t.Fatalf("normalize #ABC = %q, %v", got, err)
	}
	if got, err := NormalizeDirColor("#C8A25A"); err != nil || got != "#c8a25a" {
		t.Fatalf("normalize #C8A25A = %q, %v", got, err)
	}
	if got, err := NormalizeDirColor(""); err != nil || got != "" {
		t.Fatalf("normalize empty = %q, %v", got, err)
	}
	for _, bad := range []string{"red", "#12", "#12345", "#1234567", "#GGGGGG", "123456"} {
		if _, err := NormalizeDirColor(bad); !errors.Is(err, ErrInvalidColor) {
			t.Fatalf("normalize %q err = %v, want ErrInvalidColor", bad, err)
		}
	}

	// 设置单目录颜色（大小写归一）
	col, err := s.SetDirColor("root/notes/工作", "#C8A25A", false)
	if err != nil || col != "#c8a25a" {
		t.Fatalf("set color = %q, %v", col, err)
	}
	if _, err := s.SetDirColor("root/notes/工作", "not-a-color", false); !errors.Is(err, ErrInvalidColor) {
		t.Fatalf("bad color err = %v", err)
	}
	// 递归应用到子树；不影响兄弟目录
	if _, err := s.SetDirColor("root/notes/工作", "#6FA9A4", true); err != nil {
		t.Fatalf("recursive set: %v", err)
	}
	roots := treeRoots(s, "", "")
	notesRoot := treeNodeByPath(t, roots, "root/notes")
	var work, sub, other *TreeNode
	for _, d := range notesRoot.Dirs {
		switch d.Path {
		case "root/notes/工作":
			work = d
		case "root/notes/其他":
			other = d
		}
	}
	if work != nil && len(work.Dirs) > 0 {
		sub = work.Dirs[0]
	}
	if work == nil || work.Color != "#6fa9a4" || sub == nil || sub.Color != "#6fa9a4" {
		t.Fatalf("recursive color not applied: work=%+v sub=%+v", work, sub)
	}
	if other == nil || other.Color != "" {
		t.Fatalf("sibling color should stay empty: %+v", other)
	}

	// 子目录也可设色（root 之下无内置特例）
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	if col, err := s.SetDirColor("root/inbox", "#7c8fc4", false); err != nil || col != "#7c8fc4" {
		t.Fatalf("root color = %q, %v", col, err)
	}
	if col := treeNodeByPath(t, treeRoots(s, "", ""), "root/inbox").Color; col != "#7c8fc4" {
		t.Fatalf("inbox tree color = %q", col)
	}

	// 清除（递归清除子树全部颜色）
	if _, err := s.SetDirColor("root/notes/工作", "", true); err != nil {
		t.Fatalf("clear recursive: %v", err)
	}
	roots = treeRoots(s, "", "")
	work = nil
	for _, d := range treeNodeByPath(t, roots, "root/notes").Dirs {
		if d.Path == "root/notes/工作" {
			work = d
		}
	}
	if work == nil || work.Color != "" || (len(work.Dirs) > 0 && work.Dirs[0].Color != "") {
		t.Fatalf("recursive clear failed: %+v", work)
	}

	// 不存在目录 404
	if _, err := s.SetDirColor("root/notes/不存在", "#123456", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing dir err = %v", err)
	}
}

func TestDirColorFollowsRenameAndMove(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/notes/原目录/子"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/inbox/目标"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetDirColor("root/notes/原目录", "#c98a76", true); err != nil {
		t.Fatal(err)
	}

	// 重命名：颜色跟随
	if _, err := s.RenameDir("root/notes/原目录", "root/notes/新目录"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	tree := treeRoots(s, "", "")
	findColor := func(roots []*TreeNode, path string) (string, bool) {
		var walk func(list []*TreeNode) (string, bool)
		walk = func(list []*TreeNode) (string, bool) {
			for _, n := range list {
				if n.Path == path {
					return n.Color, true
				}
				if c, ok := walk(n.Dirs); ok {
					return c, true
				}
			}
			return "", false
		}
		return walk(roots)
	}
	if c, ok := findColor(tree, "root/notes/新目录"); !ok || c != "#c98a76" {
		t.Fatalf("rename lost color: %q %v", c, ok)
	}
	if c, ok := findColor(tree, "root/notes/新目录/子"); !ok || c != "#c98a76" {
		t.Fatalf("rename lost child color: %q %v", c, ok)
	}

	// 移动：颜色跟随
	newPath, err := s.MoveDir("root/notes/新目录", "root/inbox/目标", 0)
	if err != nil || newPath != "root/inbox/目标/新目录" {
		t.Fatalf("move: %q %v", newPath, err)
	}
	tree = treeRoots(s, "", "")
	if c, ok := findColor(tree, "root/inbox/目标/新目录"); !ok || c != "#c98a76" {
		t.Fatalf("move lost color: %q %v", c, ok)
	}
	if c, ok := findColor(tree, "root/inbox/目标/新目录/子"); !ok || c != "#c98a76" {
		t.Fatalf("move lost child color: %q %v", c, ok)
	}

	// 删除目录后颜色条目清理（重建同名目录应为空色）
	if _, err := s.CreateDir("root/inbox/待删"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetDirColor("root/inbox/待删", "#a3a46a", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteDir("root/inbox/待删"); err != nil {
		t.Fatalf("delete dir: %v", err)
	}
	if _, err := s.CreateDir("root/inbox/待删"); err != nil {
		t.Fatal(err)
	}
	if c, _ := findColor(treeRoots(s, "", ""), "root/inbox/待删"); c != "" {
		t.Fatalf("recreated dir should have no color, got %q", c)
	}
}

func TestSearchSnippetsAndTotal(t *testing.T) {
	s := newTestStore(t)
	// 短查询（2 字，LIKE 路径）：前后各取上下文并多处标记
	longBody := strings.Repeat("前文", 30) + "部署流程梳理" + strings.Repeat("中间", 10) + "再部署一次" + strings.Repeat("后文", 30)
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNote("root/inbox", longBody+"\n", nil); err != nil {
		t.Fatal(err)
	}
	// 长查询（>=3 字，FTS 路径）：正文含 HTML 标签与 & 符号，必须被转义
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNote("root/inbox", "a&b部署细节<img src=x onerror=alert(1)><b>粗体</b>\n", nil); err != nil {
		t.Fatal(err)
	}
	// 标题命中、正文无命中：snippet 为空
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNote("root/inbox", "另一篇\n\n这里完全没有命中词。\n", nil, "部署标题"); err != nil {
		t.Fatal(err)
	}
	// 多条用于测 total
	for i := 0; i < 4; i++ {
		if _, err := s.CreateDir("root/notes"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateNote("root/notes", fmt.Sprintf("额外部署笔记 %d\n\n正文 %d 部署\n", i, i), nil); err != nil {
			t.Fatal(err)
		}
	}

	// 2 字短查询：LIKE 路径，带 mark 与上下文，且窗口内多处命中都标记
	hits, total, err := s.SearchWithTotal("部署", 20)
	if err != nil {
		t.Fatalf("short search: %v", err)
	}
	if total != 7 || len(hits) != 7 {
		t.Fatalf("total=%d hits=%d, want 7", total, len(hits))
	}
	foundLong := false
	titleOnly := false
	for _, h := range hits {
		if strings.Contains(h.Snippet, "前文") && strings.Contains(h.Snippet, "流程梳理") {
			foundLong = true
			if !strings.Contains(h.Snippet, "<mark>部署</mark>") {
				t.Fatalf("short snippet missing mark: %q", h.Snippet)
			}
			if !strings.Contains(h.Snippet, "…") {
				t.Fatalf("short snippet missing ellipsis context: %q", h.Snippet)
			}
			if strings.Count(h.Snippet, "<mark>部署</mark>") < 2 {
				t.Fatalf("short snippet should mark multiple hits: %q", h.Snippet)
			}
		}
		if h.Title == "部署标题" {
			titleOnly = true
			if h.Snippet != "" {
				t.Fatalf("title-only hit snippet should be empty, got %q", h.Snippet)
			}
		}
	}
	if !foundLong || !titleOnly {
		t.Fatalf("expected long snippet + title-only empty snippet: long=%v titleOnly=%v hits=%+v", foundLong, titleOnly, hits)
	}

	// 长查询：FTS 路径，HTML 转义，仅保留自己的 <mark>
	hits, total, err = s.SearchWithTotal("部署细节", 20)
	if err != nil {
		t.Fatalf("fts search: %v", err)
	}
	if total != 1 || len(hits) != 1 {
		t.Fatalf("fts total=%d hits=%d, want 1", total, len(hits))
	}
	sn := hits[0].Snippet
	if !strings.Contains(sn, "<mark>部署细节</mark>") {
		t.Fatalf("fts snippet missing mark: %q", sn)
	}
	if strings.Contains(sn, "<img") || strings.Contains(sn, "<b>") {
		t.Fatalf("fts snippet leaked raw HTML: %q", sn)
	}
	if !strings.Contains(sn, "&lt;img") || !strings.Contains(sn, "&amp;") {
		t.Fatalf("fts snippet not escaped: %q", sn)
	}

	// total 不受 limit 限制
	hits, total, err = s.SearchWithTotal("部署", 2)
	if err != nil || total != 7 || len(hits) != 2 {
		t.Fatalf("total with limit: hits=%d total=%d err=%v", len(hits), total, err)
	}

	// 含特殊字符（< / "）的查询不报错
	for _, q := range []string{"<", `"`, `部署"细节`, "<img"} {
		if _, _, err := s.SearchWithTotal(q, 10); err != nil {
			t.Fatalf("search %q err = %v", q, err)
		}
	}
}

func TestSearchLikeWildcardsLiteral(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	pct, err := s.CreateNote("root/inbox", "完成度 100%达成\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	under, err := s.CreateNote("root/inbox", "变量 user_id 说明\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	slash, err := s.CreateNote("root/inbox", `路径 a\b 示例`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNote("root/inbox", "普通笔记没有特殊符号\n", nil); err != nil {
		t.Fatal(err)
	}

	// % 只命中含字面量 % 的笔记（不能把全部笔记当通配匹配）
	hits, total, err := s.SearchWithTotal("%", 20)
	if err != nil {
		t.Fatalf("search %%: %v", err)
	}
	if total != 1 || len(hits) != 1 || hits[0].ID != pct.ID {
		t.Fatalf("search %% = %d hits %+v, want only pct", total, hits)
	}
	if !strings.Contains(hits[0].Snippet, "<mark>%</mark>") {
		t.Fatalf("percent snippet = %q", hits[0].Snippet)
	}
	// _ 只命中含字面量下划线的笔记
	hits, total, err = s.SearchWithTotal("_", 20)
	if err != nil || total != 1 || len(hits) != 1 || hits[0].ID != under.ID {
		t.Fatalf("search _ = %d %+v err=%v, want only under", total, hits, err)
	}
	// \ 只命中含字面量反斜杠的笔记
	hits, total, err = s.SearchWithTotal(`\`, 20)
	if err != nil || total != 1 || len(hits) != 1 || hits[0].ID != slash.ID {
		t.Fatalf("search backslash = %d %+v err=%v, want only slash", total, hits, err)
	}
	// 含通配符但不存在的组合：无命中，不能退化成全部
	hits, total, err = s.SearchWithTotal("100_", 20)
	if err != nil || total != 0 || len(hits) != 0 {
		t.Fatalf("search 100_ = %d %+v err=%v, want 0", total, hits, err)
	}
	hits, total, err = s.SearchWithTotal("100%达成", 20)
	if err != nil || total != 1 || len(hits) != 1 || hits[0].ID != pct.ID {
		t.Fatalf("search 100%%达成 = %d %+v err=%v", total, hits, err)
	}
}

func TestTopLevelDirsUnderRoot(t *testing.T) {
	s := newTestStore(t)

	// 全新数据只有 root；顶层目录顺序完全由 Folders["root"].Dirs 决定
	if paths := s.AllDirs(); !strSliceEqual(paths, []string{RootDir}) {
		t.Fatalf("fresh AllDirs = %v, want [root]", paths)
	}
	if _, err := s.CreateDir("root/导入资料/例会"); err != nil {
		t.Fatalf("CreateDir top-level nested: %v", err)
	}
	if _, err := s.CreateDir("root/导入"); err != nil {
		t.Fatalf("CreateDir 导入: %v", err)
	}
	paths := s.AllDirs()
	wantOrder := []string{"root", "root/导入资料", "root/导入资料/例会", "root/导入"}
	if !strSliceEqual(paths, wantOrder) {
		t.Fatalf("AllDirs = %v, want %v", paths, wantOrder)
	}
	rootNode := s.BuildTree("", "")
	if rootNode.Path != RootDir || rootNode.Name != RootDirName {
		t.Fatalf("BuildTree root = %+v", rootNode)
	}
	gotRoots := make([]string, 0, len(rootNode.Dirs))
	for _, r := range rootNode.Dirs {
		gotRoots = append(gotRoots, r.Path)
	}
	if strings.Join(gotRoots, ",") != "root/导入资料,root/导入" {
		t.Fatalf("BuildTree dirs = %v", gotRoots)
	}

	// 笔记可以落在任意目录及根级
	n, err := s.CreateNote("root/导入资料/例会", "例会正文", nil, "项目周会")
	if err != nil || n.Dir != "root/导入资料/例会" {
		t.Fatalf("CreateNote top-level: %+v, %v", n, err)
	}
	rootNote, err := s.CreateNote("", "根级笔记正文", nil, "根级周会")
	if err != nil || rootNote.Dir != RootDir {
		t.Fatalf("CreateNote root: %+v, %v", rootNote, err)
	}
	// 顶层目录可重命名（子树与笔记归属跟着搬）
	if _, err := s.RenameDir("root/导入资料", "root/归档"); err != nil {
		t.Fatalf("RenameDir top-level: %v", err)
	}
	got, err := s.ReadNote(n.ID)
	if err != nil || got.Dir != "root/归档/例会" {
		t.Fatalf("note dir after rename = %+v, %v", got, err)
	}
	// 顶层目录可移动进另一个顶层目录
	if np, err := s.MoveDir("root/归档", "root/导入", 0); err != nil || np != "root/导入/归档" {
		t.Fatalf("MoveDir top-level -> 导入 = %q, %v", np, err)
	}
	rootNode = s.BuildTree("", "")
	gotRoots = gotRoots[:0]
	for _, r := range rootNode.Dirs {
		gotRoots = append(gotRoots, r.Path)
	}
	if strings.Join(gotRoots, ",") != "root/导入" || len(rootNode.Notes) != 1 {
		t.Fatalf("BuildTree after move = dirs %v notes %+v", gotRoots, rootNode.Notes)
	}
	// 普通顶层目录可删除；容器 root 受保护
	if _, err := s.DeleteDir("root/导入"); err != nil {
		t.Fatalf("DeleteDir top-level empty: %v", err)
	}
	if _, err := s.DeleteDir(RootDir); !errors.Is(err, ErrRootProtected) {
		t.Fatalf("DeleteDir(root) = %v, want ErrRootProtected", err)
	}
	// 非法路径仍拒绝
	for _, bad := range []string{"../evil", "root/../evil", ".hidden", "root/a//b", "inbox", "notes"} {
		if _, err := CleanDir(bad); !errors.Is(err, ErrInvalidDir) {
			t.Fatalf("CleanDir(%q) = %v, want ErrInvalidDir", bad, err)
		}
	}
}

func TestLegacyManifestWithoutRootsLoadsExtraTopDirs(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"version":1,"folders":{"inbox":{"dirs":[],"notes":[]},"notes":{"dirs":[],"notes":[]},"项目":{"dirs":["项目/子"],"notes":[]},"项目/子":{"dirs":[],"notes":[]}},"trash":{}}`
	if err := os.WriteFile(filepath.Join(dir, DirsFileName), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open legacy manifest: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	paths := s.AllDirs()
	want := []string{"root", "root/inbox", "root/notes", "root/项目", "root/项目/子"}
	if !strSliceEqual(paths, want) {
		t.Fatalf("AllDirs = %v, want %v", paths, want)
	}
	// 写回后必须是 v2、无 roots
	raw, err := os.ReadFile(filepath.Join(dir, DirsFileName))
	if err != nil {
		t.Fatal(err)
	}
	var after manifest
	if err := json.Unmarshal(raw, &after); err != nil {
		t.Fatal(err)
	}
	if after.Version != manifestVersion || after.Roots != nil {
		t.Fatalf("manifest version=%d roots=%v, want v2 without roots", after.Version, after.Roots)
	}
}
