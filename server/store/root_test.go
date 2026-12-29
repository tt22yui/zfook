package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readManifestRaw 读回磁盘上的 dirs.json 文本（用于比对迁移幂等与备份内容）。
func readManifestRaw(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, DirsFileName))
	if err != nil {
		t.Fatalf("read dirs.json: %v", err)
	}
	return b
}

// TestRootFreshDataOnlyRoot：全新数据目录只有 root，不再强建 inbox / notes，Roots 恒 nil。
func TestRootFreshDataOnlyRoot(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	var mf manifest
	if err := json.Unmarshal(readManifestRaw(t, dir), &mf); err != nil {
		t.Fatal(err)
	}
	if mf.Version != manifestVersion {
		t.Fatalf("version = %d, want %d", mf.Version, manifestVersion)
	}
	if mf.Roots != nil {
		t.Fatalf("roots should be nil in v2, got %v", mf.Roots)
	}
	if len(mf.Folders) != 1 || mf.Folders[RootDir] == nil {
		t.Fatalf("fresh folders = %v, want only root", mf.Folders)
	}
	if paths := s.AllDirs(); !strSliceEqual(paths, []string{RootDir}) {
		t.Fatalf("AllDirs = %v", paths)
	}
	root := s.BuildTree("", "")
	if root == nil || root.Path != RootDir || root.Count != 0 || len(root.Dirs) != 0 || len(root.Notes) != 0 {
		t.Fatalf("fresh tree = %+v", root)
	}
	if _, err := os.Stat(filepath.Join(dir, RootSchemaBackupName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fresh data must not create migration backup: %v", err)
	}
}

// TestRootMigrationIdempotentAndBackup：v1 清单迁移一次后重复启动结果不变，备份只写一次不覆盖。
func TestRootMigrationIdempotentAndBackup(t *testing.T) {
	dir := t.TempDir()
	legacy := `{
  "version": 1,
  "roots": ["inbox", "notes", "导入"],
  "folders": {
    "inbox": {"dirs": ["inbox/技术"], "notes": ["19f0dbdse8"]},
    "inbox/技术": {"dirs": [], "notes": [], "color": "#c8a25a"},
    "notes": {"dirs": [], "notes": ["19f0dbdse9"]},
    "导入": {"dirs": [], "notes": []}
  },
  "trash": {"19f0dbdsea": {"folder": "inbox/技术", "index": 0}}
}`
	if err := os.WriteFile(filepath.Join(dir, DirsFileName), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{NotesDirName, TrashDirName} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"19f0dbdse8", "19f0dbdse9"} {
		if err := os.WriteFile(filepath.Join(dir, NotesDirName, id+".md"), []byte("正文 "+id+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	trashID := "19f0dbdsea"
	del := time.Now().Add(-time.Hour)
	fmDel := frontMatter{Tags: []string{}, Created: del, Updated: del, DeletedAt: &del}
	if err := os.WriteFile(filepath.Join(dir, TrashDirName, trashID+".md"), []byte(fmDel.serialize("回收站正文")), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	first := readManifestRaw(t, dir)
	backup, err := os.ReadFile(filepath.Join(dir, RootSchemaBackupName))
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if string(backup) != legacy {
		t.Fatalf("backup content differs from legacy dirs.json")
	}
	var mf manifest
	if err := json.Unmarshal(first, &mf); err != nil {
		t.Fatal(err)
	}
	if mf.Version != manifestVersion || mf.Roots != nil {
		t.Fatalf("after migration version=%d roots=%v", mf.Version, mf.Roots)
	}
	wantDirs := []string{"root", "root/inbox", "root/inbox/技术", "root/notes", "root/导入"}
	if paths := s.AllDirs(); !strSliceEqual(paths, wantDirs) {
		t.Fatalf("AllDirs = %v, want %v", paths, wantDirs)
	}
	if !strSliceEqual(mf.Folders[RootDir].Dirs, []string{"root/inbox", "root/notes", "root/导入"}) {
		t.Fatalf("top-level order = %v, want legacy Roots order", mf.Folders[RootDir].Dirs)
	}
	if mf.Folders["root/inbox/技术"].Color != "#c8a25a" {
		t.Fatalf("color lost after migration: %+v", mf.Folders["root/inbox/技术"])
	}
	root := s.BuildTree("", "")
	if root.Count != 2 || len(root.Notes) != 0 {
		t.Fatalf("root notes should be empty after migration: %+v", root)
	}
	got, err := s.ReadNote("19f0dbdse8")
	if err != nil || got.Dir != "root/inbox" {
		t.Fatalf("inbox note dir = %+v, err=%v", got, err)
	}
	trash, err := s.ListTrash()
	if err != nil || len(trash) != 1 || trash[0].Dir != "root/inbox/技术" {
		t.Fatalf("trash after migration = %+v, err=%v", trash, err)
	}
	s.Close()

	// 第二次启动：不能二次加前缀（不能出现 root/root/inbox）
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer s2.Close()
	second := readManifestRaw(t, dir)
	if string(second) != string(first) {
		t.Fatalf("migration not idempotent:\nfirst=%s\nsecond=%s", first, second)
	}
	backup2, err := os.ReadFile(filepath.Join(dir, RootSchemaBackupName))
	if err != nil || string(backup2) != legacy {
		t.Fatalf("backup overwritten on second Open: %v", err)
	}
	if paths := s2.AllDirs(); !strSliceEqual(paths, wantDirs) {
		t.Fatalf("AllDirs after second Open = %v", paths)
	}
}

// TestRootMigrationLegacyDirNamedRoot：旧顶层用户目录叫 root 时零特例前缀化成 root/root。
func TestRootMigrationLegacyDirNamedRoot(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"version":1,"roots":["root","工作"],"folders":{"root":{"dirs":["root/子"],"notes":[]},"root/子":{"dirs":[],"notes":[]},"工作":{"dirs":[],"notes":[]}},"trash":{}}`
	if err := os.WriteFile(filepath.Join(dir, DirsFileName), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	want := []string{"root", "root/root", "root/root/子", "root/工作"}
	if paths := s.AllDirs(); !strSliceEqual(paths, want) {
		t.Fatalf("AllDirs = %v, want %v", paths, want)
	}
}

// TestRootProtected：root 不可重命名 / 移动 / 删除，返回 ErrRootProtected 且内容不受影响。
func TestRootProtected(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/保留"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNote("root/保留", "不能受影响的笔记", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		func() error { _, e := s.RenameDir(RootDir, "root/改名"); return e }(),
		func() error { _, e := s.RenameDir("root/保留", RootDir); return e }(),
		func() error { _, e := s.MoveDir(RootDir, "root/保留", 0); return e }(),
		func() error { _, e := s.DeleteDir(RootDir); return e }(),
	} {
		if !errors.Is(err, ErrRootProtected) {
			t.Fatalf("err = %v, want ErrRootProtected", err)
		}
	}
	if paths := s.AllDirs(); !strSliceEqual(paths, []string{"root", "root/保留"}) {
		t.Fatalf("root subtree changed: %v", paths)
	}
	got, err := s.ReadNote(n.ID)
	if err != nil || got.Dir != "root/保留" || got.Content != "不能受影响的笔记" {
		t.Fatalf("note changed: %+v, err=%v", got, err)
	}
	// root 自身仍可挂根级笔记（保护的是目录结构，不是禁止往 root 写笔记）
	rootNote, err := s.CreateNote(RootDir, "根级笔记", nil)
	if err != nil || rootNote.Dir != RootDir {
		t.Fatalf("CreateNote(root) = %+v, err=%v", rootNote, err)
	}
	if root := s.BuildTree("", ""); len(root.Notes) != 1 || root.Notes[0].ID != rootNote.ID {
		t.Fatalf("root notes = %+v", root.Notes)
	}
}

// TestRootLevelNotesCRUDMoveAndRestore：根级笔记的创建（空/不存在目录兜底）、改名/移动/回收站恢复。
func TestRootLevelNotesCRUDMoveAndRestore(t *testing.T) {
	s := newTestStore(t)
	// 空目录 / 不存在的目录都不自动建目录，落到 root
	for _, dir := range []string{"", "root/不存在的目录", "root/已删除目录"} {
		n, err := s.CreateNote(dir, "兜底正文 "+dir, nil)
		if err != nil {
			t.Fatalf("CreateNote(%q): %v", dir, err)
		}
		if n.Dir != RootDir {
			t.Fatalf("CreateNote(%q).Dir = %q, want root", dir, n.Dir)
		}
	}
	if paths := s.AllDirs(); !strSliceEqual(paths, []string{RootDir}) {
		t.Fatalf("CreateNote auto-created dirs: %v", paths)
	}
	root := s.BuildTree("", "")
	if len(root.Notes) != 3 {
		t.Fatalf("root notes = %d, want 3", len(root.Notes))
	}
	top := root.Notes[0].ID

	// 更新与读取
	upd, err := s.UpdateNote(top, "改过的根级笔记", nil, nil)
	if err != nil || upd.Dir != RootDir || upd.Title != "改过的根级笔记" {
		t.Fatalf("UpdateNote = %+v, err=%v", upd, err)
	}
	// 从 root 移到 root/子（MoveNote 保留自动建目录），再移回 root
	moved, err := s.MoveNote(top, "root/子", 0)
	if err != nil || moved.Dir != "root/子" {
		t.Fatalf("MoveNote -> root/子 = %+v, err=%v", moved, err)
	}
	back, err := s.MoveNote(top, "", 0)
	if err != nil || back.Dir != RootDir {
		t.Fatalf("MoveNote -> root = %+v, err=%v", back, err)
	}
	// 删除后回收站记录 root，恢复回 root 顶部
	deleted, err := s.DeleteNote(top)
	if err != nil || deleted.Dir != RootDir {
		t.Fatalf("DeleteNote = %+v, err=%v", deleted, err)
	}
	trash, err := s.ListTrash()
	if err != nil || len(trash) != 1 || trash[0].Dir != RootDir {
		t.Fatalf("ListTrash = %+v, err=%v", trash, err)
	}
	restored, err := s.RestoreTrash(top)
	if err != nil || restored.Dir != RootDir {
		t.Fatalf("RestoreTrash = %+v, err=%v", restored, err)
	}
	root = s.BuildTree("", "")
	if len(root.Notes) != 3 || root.Notes[0].ID != top {
		t.Fatalf("restored note not at root top: %+v", root.Notes)
	}
}

// TestRootOrphanAndTrashFallback：孤儿笔记、回收站无效 Folder、恢复时原目录不存在 → 全部落 root 顶部。
func TestRootOrphanAndTrashFallback(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{NotesDirName, TrashDirName} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	orphan := "19f0dbdsea"
	if err := os.WriteFile(filepath.Join(dir, NotesDirName, orphan+".md"), []byte("孤儿笔记\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	del := time.Now().Add(-time.Hour)
	fmDel := frontMatter{Tags: []string{}, Created: del, Updated: del, DeletedAt: &del}
	badTrash := "19f0dbdseb"
	noRecTrash := "19f0dbdsec"
	for _, id := range []string{badTrash, noRecTrash} {
		if err := os.WriteFile(filepath.Join(dir, TrashDirName, id+".md"), []byte(fmDel.serialize("回收站 "+id)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rawMF := `{"version":2,"folders":{"root":{"dirs":[],"notes":[]}},"trash":{"` + badTrash + `":{"folder":"","index":0},"` + noRecTrash + `":{"folder":"已经删掉的目录","index":0}}}`
	if err := os.WriteFile(filepath.Join(dir, DirsFileName), []byte(rawMF), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	root := s2.BuildTree("", "")
	if len(root.Notes) != 1 || root.Notes[0].ID != orphan {
		t.Fatalf("orphan should land at root top: %+v", root.Notes)
	}
	for _, id := range []string{badTrash, noRecTrash} {
		if te := s2.mf.Trash[id]; te == nil || te.Folder != RootDir {
			t.Fatalf("trash[%s] = %+v, want folder root", id, te)
		}
	}
	// 恢复时原目录已被删除 → 落到 root 顶部
	restored, err := s2.RestoreTrash(badTrash)
	if err != nil || restored.Dir != RootDir {
		t.Fatalf("RestoreTrash(badTrash) = %+v, err=%v", restored, err)
	}
	root = s2.BuildTree("", "")
	if len(root.Notes) != 2 || root.Notes[0].ID != badTrash {
		t.Fatalf("restored note not at root top: %+v", root.Notes)
	}
}

// TestRootInboxNotesAreOrdinaryDirsAndRecreate：root/inbox 与 root/notes 可改名/移动/删除，
// 删后可重建同名目录；子树笔记进回收站时保留 root/... 归属。
func TestRootInboxNotesAreOrdinaryDirsAndRecreate(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateDir("root/inbox/子"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNote("root/inbox/子", "旧收件箱笔记", nil)
	if err != nil {
		t.Fatal(err)
	}
	// 改名
	if p, err := s.RenameDir("root/inbox", "root/收件箱改名"); err != nil || p != "root/收件箱改名" {
		t.Fatalf("RenameDir(root/inbox) = %q, %v", p, err)
	}
	// 整棵子树移动到 root/notes 之下
	if _, err := s.CreateDir("root/notes"); err != nil {
		t.Fatal(err)
	}
	if p, err := s.MoveDir("root/收件箱改名", "root/notes", 0); err != nil || p != "root/notes/收件箱改名" {
		t.Fatalf("MoveDir(root/收件箱改名) = %q, %v", p, err)
	}
	if got, err := s.ReadNote(n.ID); err != nil || got.Dir != "root/notes/收件箱改名/子" {
		t.Fatalf("note dir after move = %+v, err=%v", got, err)
	}
	// 删除整棵子树：笔记进回收站并记下 root/notes/收件箱改名/子
	cnt, err := s.DeleteDir("root/notes/收件箱改名")
	if err != nil || cnt != 1 {
		t.Fatalf("DeleteDir = %d, %v", cnt, err)
	}
	trash, err := s.ListTrash()
	if err != nil || len(trash) != 1 || trash[0].Dir != "root/notes/收件箱改名/子" {
		t.Fatalf("trash = %+v, err=%v", trash, err)
	}
	// 删后重建同名目录 inbox / notes：行为与普通目录一致（普通笔记不再自动落到这里）
	if _, err := s.CreateDir("root/inbox"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDir("root/notes"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNote("inbox", "陈旧客户端的非法路径", nil); !errors.Is(err, ErrInvalidDir) {
		t.Fatalf("CreateNote(inbox) err = %v, want ErrInvalidDir", err)
	}
	auto, err := s.CreateNote("root/已删除目录", "陈旧前端的失效路径", nil)
	if err != nil || auto.Dir != RootDir {
		t.Fatalf("CreateNote(root/已删除目录) = %+v, err=%v, want fallback root", auto, err)
	}
	manual, err := s.CreateNote("root/inbox", "新建的 inbox 目录笔记", nil)
	if err != nil || manual.Dir != "root/inbox" {
		t.Fatalf("CreateNote(root/inbox) = %+v, err=%v", manual, err)
	}
	if _, err := s.DeleteDir("root/notes"); err != nil {
		t.Fatalf("DeleteDir(root/notes) = %v", err)
	}
	// 恢复已删目录里的笔记：原目录不存在 → root 顶部
	restored, err := s.RestoreTrash(n.ID)
	if err != nil || restored.Dir != RootDir {
		t.Fatalf("RestoreTrash = %+v, err=%v", restored, err)
	}
}

// TestRootPathHelpers：CleanDir / NormDir / FallbackDir 三类入口口径。
func TestRootPathHelpers(t *testing.T) {
	good := map[string]string{
		"root":       "root",
		" root/ ":    "root",
		"/root/a/":   "root/a",
		"root\\a\\b": "root/a/b",
	}
	for in, want := range good {
		got, err := CleanDir(in)
		if err != nil || got != want {
			t.Fatalf("CleanDir(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", ".", "inbox", "notes", "../evil", "root/../evil", "root/a//b", "root/.hidden", "a/root"} {
		if got, err := CleanDir(bad); !errors.Is(err, ErrInvalidDir) {
			t.Fatalf("CleanDir(%q) = %q, %v; want ErrInvalidDir", bad, got, err)
		}
	}
	for _, empty := range []string{"", "  "} {
		if got, err := NormDir(empty); err != nil || got != RootDir {
			t.Fatalf("NormDir(%q) = %q, %v; want root", empty, got, err)
		}
	}
	for _, in := range []string{"", "inbox", "../evil", "root/../x"} {
		if got := FallbackDir(in); got != RootDir {
			t.Fatalf("FallbackDir(%q) = %q, want root", in, got)
		}
	}
	if got := FallbackDir("root/工作"); got != "root/工作" {
		t.Fatalf("FallbackDir(root/工作) = %q", got)
	}
	if !IsRootDir("root") || IsRootDir("root/inbox") {
		t.Fatal("IsRootDir semantic mismatch")
	}
	if !strings.HasPrefix(FallbackDir(""), "root") {
		t.Fatal("unreachable")
	}
}
