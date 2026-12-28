package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	NotesDirName       = "notes"
	TrashDirName       = ".trash"
	AttachmentsDirName = "attachments"
	UIDirName          = ".ui.json"
	IndexFileName      = ".index.db"
	DirsFileName       = "dirs.json"
	TrashKeepDays      = 30
)

// folderEntry 是目录树里的一个目录节点：Dirs 是有序子目录的完整路径，Notes 是有序笔记 ID。
// 所有目录（含 inbox / notes 两个顶层）都平铺存在 manifest.Folders 里，键是完整路径。
type folderEntry struct {
	Dirs  []string `json:"dirs"`
	Notes []string `json:"notes"`
	// Color 是目录颜色（#rrggbb 小写）；空字符串表示未设色（前端用默认色）。
	Color string `json:"color,omitempty"`
}

// trashEntry 记录回收站里一篇笔记原来的位置，用于恢复时回到原目录与原位置。
type trashEntry struct {
	Folder string `json:"folder"`
	Index  int    `json:"index"`
}

// manifest 是 /data/dirs.json 的结构：目录树、目录顺序、笔记顺序与回收站归属的唯一真相源。
// 笔记文件本身只存内容与 tags/created/updated/deleted。
type manifest struct {
	Version int `json:"version"`
	// Roots 是顶层目录顺序：inbox、notes 固定在前，导入生成的顶层目录（如「导入」「导入资料」）
	// 追加在后，与它们平级。Folders 里所有目录仍按完整路径平铺存放。
	Roots   []string                `json:"roots,omitempty"`
	Folders map[string]*folderEntry `json:"folders"`
	Trash   map[string]*trashEntry  `json:"trash,omitempty"`
}

func newManifest() *manifest {
	return &manifest{
		Version: 1,
		Roots:   []string{"inbox", "notes"},
		Folders: map[string]*folderEntry{
			"inbox": {Dirs: []string{}, Notes: []string{}},
			"notes": {Dirs: []string{}, Notes: []string{}},
		},
		Trash: map[string]*trashEntry{},
	}
}

// isRootDir 内置顶层目录（inbox / notes）：不可重命名、删除或移动。
func isRootDir(d string) bool { return d == "inbox" || d == "notes" }

// isTopDir 是否为顶层目录路径（含 inbox / notes 与导入创建的顶层目录）。
func isTopDir(d string) bool { return d != "" && !strings.Contains(d, "/") }

// validFolderPath 要求路径是规范化的 CleanDir 结果。
func validFolderPath(p string) bool {
	if p == "" {
		return false
	}
	clean, err := CleanDir(p)
	return err == nil && clean == p
}

// folderFor 返回笔记所属目录（找不到时兜底 inbox）。
func (m *manifest) folderFor(id string) string {
	for f, e := range m.Folders {
		for _, nid := range e.Notes {
			if nid == id {
				return f
			}
		}
	}
	return "inbox"
}

// ensureFolderEntryLocked 确保目录及其所有祖先在 manifest 里存在；
// 新建的子目录追加到父目录末尾，新建的顶层目录追加到 Roots 末尾。
func (s *Store) ensureFolderEntryLocked(path string) (bool, error) {
	clean, err := CleanDir(path)
	if err != nil {
		return false, err
	}
	if _, ok := s.mf.Folders[clean]; ok {
		return false, nil
	}
	if isTopDir(clean) {
		if !containsStr(s.mf.Roots, clean) {
			s.mf.Roots = append(s.mf.Roots, clean)
		}
		s.mf.Folders[clean] = &folderEntry{Dirs: []string{}, Notes: []string{}}
		return true, nil
	}
	parent := dirOf(clean)
	if _, err := s.ensureFolderEntryLocked(parent); err != nil {
		return false, err
	}
	if pe := s.mf.Folders[parent]; pe != nil && !containsStr(pe.Dirs, clean) {
		pe.Dirs = append(pe.Dirs, clean)
	}
	s.mf.Folders[clean] = &folderEntry{Dirs: []string{}, Notes: []string{}}
	return true, nil
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func removeStr(list []string, v string) ([]string, bool) {
	out := make([]string, 0, len(list))
	found := false
	for _, x := range list {
		if x == v && !found {
			found = true
			continue
		}
		out = append(out, x)
	}
	return out, found
}

func clampIndex(i, n int) int {
	if i < 0 {
		return 0
	}
	if i > n {
		return n
	}
	return i
}

func insertStr(list []string, idx int, v string) []string {
	idx = clampIndex(idx, len(list))
	list = append(list, "")
	copy(list[idx+1:], list[idx:])
	list[idx] = v
	return list
}

func sortedKeys(m map[string]*folderEntry) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

/* ---------------- load / save ---------------- */

// loadManifest 读取 dirs.json。missingOrCorrupt=true 表示需要回写（首次创建或文件损坏重建）。
func (s *Store) loadManifest() (mf *manifest, missingOrCorrupt bool, err error) {
	p := filepath.Join(s.Root, DirsFileName)
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return newManifest(), true, nil
		}
		return nil, false, err
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		// 目录层级 / 自定义排序 / 回收站原位置只在 dirs.json 里，笔记正文不会丢但
		// 这些信息一覆盖就永远找不回来。所以先把损坏的原文件另存一份再重建。
		backup := p + ".corrupt-" + strconv.FormatInt(time.Now().Unix(), 10)
		if berr := os.Rename(p, backup); berr != nil {
			log.Printf("zfook: dirs.json 解析失败（%v），且备份失败（%v），按笔记重新生成目录树", err, berr)
		} else {
			log.Printf("zfook: dirs.json 解析失败（%v），原文件已备份到 %s，按笔记重新生成目录树", err, backup)
		}
		return newManifest(), true, nil
	}
	if m.Folders == nil {
		m.Folders = map[string]*folderEntry{}
	}
	if m.Trash == nil {
		m.Trash = map[string]*trashEntry{}
	}
	m.Version = 1
	return &m, false, nil
}

// saveManifestLocked 原子写 dirs.json（调用方需持有 s.mu 写锁，或处于 Open 单线程阶段）。
func (s *Store) saveManifestLocked() error {
	s.mf.Version = 1
	b, err := json.MarshalIndent(s.mf, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeAtomic(filepath.Join(s.Root, DirsFileName), b)
}

/* ---------------- reconcile（自愈） ---------------- */

// scanActiveFiles 返回 /data/notes 下所有合法的扁平笔记 ID 集合。
func (s *Store) scanActiveFiles() map[string]bool {
	out := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(s.Root, NotesDirName))
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".md")
		if isSnowID(id) {
			out[id] = true
		}
	}
	return out
}

// scanTrashFiles 返回 /data/.trash 下所有合法的回收站笔记 ID 集合。
func (s *Store) scanTrashFiles() map[string]bool {
	out := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(s.Root, TrashDirName))
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".md")
		if isSnowID(id) {
			out[id] = true
		}
	}
	return out
}

func (s *Store) orphanNotesSorted(ids []string) []string {
	type item struct {
		id      string
		updated int64
	}
	items := make([]item, 0, len(ids))
	for _, id := range ids {
		var upd int64
		p := filepath.Join(s.Root, NotesDirName, id+".md")
		if info, err := os.Stat(p); err == nil {
			upd = info.ModTime().UnixNano()
			if raw, err := os.ReadFile(p); err == nil {
				n := parseFile(id, raw, info.ModTime())
				upd = n.Updated.UnixNano()
			}
		}
		items = append(items, item{id: id, updated: upd})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].updated != items[j].updated {
			return items[i].updated > items[j].updated
		}
		return items[i].id > items[j].id
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.id
	}
	return out
}

// reconcileLocked 以磁盘为准修复 manifest：保证目录链完整、笔记不重不漏、回收站记录有效。
// 返回是否有改动。调用方需持有写锁（或处于 Open 单线程阶段）。
func (s *Store) reconcileLocked() bool {
	mf := s.mf
	changed := false

	// 1. 内置顶层目录必须存在
	for _, r := range []string{"inbox", "notes"} {
		if _, ok := mf.Folders[r]; !ok {
			mf.Folders[r] = &folderEntry{Dirs: []string{}, Notes: []string{}}
			changed = true
		}
	}

	// 2. 丢弃非法/空目录项，补全缺失的祖先链
	for f, e := range mf.Folders {
		if e == nil || !validFolderPath(f) {
			delete(mf.Folders, f)
			changed = true
		}
	}
	keys := sortedKeys(mf.Folders)
	for _, f := range keys {
		if isTopDir(f) {
			continue
		}
		parent := dirOf(f)
		if _, ok := mf.Folders[parent]; !ok {
			if c, err := s.ensureFolderEntryLocked(parent); err == nil && c {
				changed = true
			}
		}
	}

	// 2b. 顶层目录顺序：inbox、notes 固定在最前，其余顶层目录（导入生成）保留自定义顺序、缺的按名字补末尾
	newRoots := make([]string, 0, len(mf.Roots)+2)
	seenRoots := map[string]bool{}
	for _, r := range mf.Roots {
		if !isTopDir(r) || seenRoots[r] {
			changed = true
			continue
		}
		if _, ok := mf.Folders[r]; !ok {
			changed = true
			continue
		}
		seenRoots[r] = true
		newRoots = append(newRoots, r)
	}
	// inbox / notes 必须在前两个位置
	ordered := make([]string, 0, len(newRoots)+2)
	for _, r := range []string{"inbox", "notes"} {
		ordered = append(ordered, r)
		if !seenRoots[r] {
			seenRoots[r] = true
			changed = true
		}
	}
	for _, r := range newRoots {
		if !isRootDir(r) {
			ordered = append(ordered, r)
		}
	}
	extra := make([]string, 0)
	for f := range mf.Folders {
		if isTopDir(f) && !seenRoots[f] {
			extra = append(extra, f)
		}
	}
	sort.Strings(extra)
	for _, r := range extra {
		seenRoots[r] = true
		ordered = append(ordered, r)
		changed = true
	}
	if !strSliceEqual(ordered, mf.Roots) {
		mf.Roots = ordered
		changed = true
	}

	// 3. 每个目录的 Dirs 必须恰好列出其直接子目录（保序，缺的按名字补到末尾）
	for _, f := range sortedKeys(mf.Folders) {
		e := mf.Folders[f]
		children := []string{}
		for child := range mf.Folders {
			if dirOf(child) == f && child != f {
				children = append(children, child)
			}
		}
		sort.Strings(children)
		childSet := map[string]bool{}
		for _, c := range children {
			childSet[c] = true
		}
		newDirs := []string{}
		seen := map[string]bool{}
		for _, c := range e.Dirs {
			if childSet[c] && !seen[c] {
				seen[c] = true
				newDirs = append(newDirs, c)
			}
		}
		for _, c := range children {
			if !seen[c] {
				seen[c] = true
				newDirs = append(newDirs, c)
			}
		}
		if !strSliceEqual(newDirs, e.Dirs) {
			e.Dirs = newDirs
			changed = true
		}
		if e.Notes == nil {
			e.Notes = []string{}
		}
	}

	// 4. 笔记：沿目录树顺序去重、去掉磁盘上不存在的；磁盘上没登记的孤儿笔记按更新时间倒序补到 inbox 顶部
	active := s.scanActiveFiles()
	seenNotes := map[string]bool{}
	visitedFolders := map[string]bool{}
	var walk func(f string)
	walk = func(f string) {
		e, ok := mf.Folders[f]
		if !ok || visitedFolders[f] {
			return
		}
		visitedFolders[f] = true
		newNotes := make([]string, 0, len(e.Notes))
		for _, id := range e.Notes {
			if !active[id] || seenNotes[id] {
				changed = true
				continue
			}
			seenNotes[id] = true
			newNotes = append(newNotes, id)
		}
		if len(newNotes) != len(e.Notes) {
			e.Notes = newNotes
		}
		for _, c := range append([]string{}, e.Dirs...) {
			walk(c)
		}
	}
	for _, r := range mf.Roots {
		walk(r)
	}
	// 理论上所有目录都可达；保险起见给不可达目录里的笔记也留个去处
	for _, f := range sortedKeys(mf.Folders) {
		if !visitedFolders[f] {
			walk(f)
		}
	}
	orphans := []string{}
	for id := range active {
		if !seenNotes[id] {
			orphans = append(orphans, id)
		}
	}
	if len(orphans) > 0 {
		sorted := s.orphanNotesSorted(orphans)
		inbox := mf.Folders["inbox"]
		inbox.Notes = append(sorted, inbox.Notes...)
		changed = true
	}

	// 5. 回收站记录与磁盘对账
	trashFiles := s.scanTrashFiles()
	for id, t := range mf.Trash {
		if !trashFiles[id] || t == nil || !isSnowID(id) {
			delete(mf.Trash, id)
			changed = true
			continue
		}
		if !validFolderPath(t.Folder) || !folderInManifest(mf, t.Folder) {
			t.Folder = "inbox"
			changed = true
		}
		if t.Index < 0 {
			t.Index = 0
			changed = true
		}
	}
	for id := range trashFiles {
		if _, ok := mf.Trash[id]; !ok {
			mf.Trash[id] = &trashEntry{Folder: "inbox", Index: 0}
			changed = true
		}
	}

	return changed
}

// folderInManifest 判断目录是否存在于 manifest 树里（含隐式祖先：祖先必在 Folders 里）。
func folderInManifest(mf *manifest, path string) bool {
	if _, ok := mf.Folders[path]; ok {
		return true
	}
	return false
}

/* ---------------- tree ops ---------------- */

// rewriteSubtreeLocked 把目录 from 及其整个子树的完整路径前缀改成 to（含 Dirs 引用与回收站归属）。
func (s *Store) rewriteSubtreeLocked(from, to string) {
	mf := s.mf
	for i, r := range mf.Roots {
		if r == from || strings.HasPrefix(r, from+"/") {
			mf.Roots[i] = to + strings.TrimPrefix(r, from)
		}
	}
	keys := make([]string, 0)
	for f := range mf.Folders {
		if f == from || strings.HasPrefix(f, from+"/") {
			keys = append(keys, f)
		}
	}
	moved := map[string]*folderEntry{}
	for _, old := range keys {
		e := mf.Folders[old]
		delete(mf.Folders, old)
		nk := to + strings.TrimPrefix(old, from)
		e.Dirs = rewritePrefixList(e.Dirs, from, to)
		moved[nk] = e
	}
	for k, v := range moved {
		mf.Folders[k] = v
	}
	for _, e := range mf.Folders {
		e.Dirs = rewritePrefixList(e.Dirs, from, to)
	}
	for _, t := range mf.Trash {
		if t.Folder == from || strings.HasPrefix(t.Folder, from+"/") {
			t.Folder = to + strings.TrimPrefix(t.Folder, from)
		}
	}
}

func rewritePrefixList(list []string, from, to string) []string {
	out := make([]string, len(list))
	for i, v := range list {
		if v == from || strings.HasPrefix(v, from+"/") {
			out[i] = to + strings.TrimPrefix(v, from)
		} else {
			out[i] = v
		}
	}
	return out
}

// NormalizeDirColor 校验并归一化目录颜色。
// 空字符串表示清除颜色（返回 ""）；接受 #RGB / #RRGGBB，统一输出 #rrggbb 小写。
// 其它输入一律返回 ErrInvalidColor。
func NormalizeDirColor(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if !strings.HasPrefix(s, "#") {
		return "", ErrInvalidColor
	}
	hex := strings.ToLower(s[1:])
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	}
	if len(hex) != 6 {
		return "", ErrInvalidColor
	}
	for i := 0; i < len(hex); i++ {
		c := hex[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", ErrInvalidColor
		}
	}
	return "#" + hex, nil
}

// SetDirColor 设置目录颜色（空字符串清除）；recursive=true 时同一颜色应用到整棵子树。
// 根目录（inbox / notes）也允许设色；目录不存在返回 ErrNotFound。
// RenameDir / MoveDir 通过 rewriteSubtreeLocked 搬移 folderEntry 指针，颜色自动跟随目录。
func (s *Store) SetDirColor(path, color string, recursive bool) (string, error) {
	pathC, err := CleanDir(path)
	if err != nil {
		return "", err
	}
	norm, err := NormalizeDirColor(color)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.mf.Folders[pathC]
	if !ok {
		return "", ErrNotFound
	}
	e.Color = norm
	if recursive {
		prefix := pathC + "/"
		for f, fe := range s.mf.Folders {
			if f == pathC || fe == nil {
				continue
			}
			if strings.HasPrefix(f, prefix) {
				fe.Color = norm
			}
		}
	}
	if err := s.saveManifestLocked(); err != nil {
		return "", err
	}
	return norm, nil
}

// CreateDir 在 manifest 里创建目录（支持多级）。已存在不算错。
func (s *Store) CreateDir(dir string) (string, error) {
	clean, err := CleanDir(dir)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed, err := s.ensureFolderEntryLocked(clean)
	if err != nil {
		return "", err
	}
	if changed {
		if err := s.saveManifestLocked(); err != nil {
			return "", err
		}
	}
	return clean, nil
}

// RenameDir 在同一个父目录下重命名目录（子目录与笔记顺序保留，回收站归属同步）。
func (s *Store) RenameDir(from, to string) (string, error) {
	fromC, err := CleanDir(from)
	if err != nil {
		return "", err
	}
	toC, err := CleanDir(to)
	if err != nil {
		return "", err
	}
	if isRootDir(fromC) || isRootDir(toC) {
		return "", ErrInvalidDir
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if fromC == toC {
		return fromC, nil
	}
	if _, ok := s.mf.Folders[fromC]; !ok {
		return "", ErrNotFound
	}
	if _, ok := s.mf.Folders[toC]; ok {
		return "", ErrConflict
	}
	if strings.HasPrefix(toC, fromC+"/") || dirOf(toC) != dirOf(fromC) {
		return "", ErrInvalidDir
	}
	s.rewriteSubtreeLocked(fromC, toC)
	if err := s.saveManifestLocked(); err != nil {
		return "", err
	}
	return toC, nil
}

// DeleteDir 删除目录及其整棵子树：子树内的笔记全部移入回收站（保留 30 天，可在回收站恢复），
// 子目录与目录项一并从 manifest 移除；目录本身不进回收站（恢复其中笔记时原目录已不存在，会回到 inbox）。
// 返回移入回收站的笔记数。根目录 inbox / notes 不可删除。
func (s *Store) DeleteDir(dir string) (int, error) {
	dirC, err := CleanDir(dir)
	if err != nil {
		return 0, err
	}
	if isRootDir(dirC) {
		return 0, ErrInvalidDir
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.mf.Folders[dirC]; !ok {
		return 0, ErrNotFound
	}

	// 收集整棵子树的目录（按路径序）与其中的笔记，记下每篇笔记的原目录与原位置
	folders := make([]string, 0, 4)
	prefix := dirC + "/"
	for k := range s.mf.Folders {
		if k == dirC || strings.HasPrefix(k, prefix) {
			folders = append(folders, k)
		}
	}
	sort.Strings(folders)

	type pendingTrash struct {
		id      string
		folder  string
		index   int
		content []byte
	}
	var pending []pendingTrash
	now := time.Now()
	for _, folder := range folders {
		fe := s.mf.Folders[folder]
		if fe == nil {
			continue
		}
		for i, id := range fe.Notes {
			clean, cerr := CleanID(id)
			if cerr != nil {
				continue
			}
			src := s.notePath(clean)
			info, serr := os.Stat(src)
			if serr != nil {
				if errors.Is(serr, fs.ErrNotExist) {
					continue
				}
				return 0, serr
			}
			raw, rerr := os.ReadFile(src)
			if rerr != nil {
				return 0, rerr
			}
			n := parseFile(clean, raw, info.ModTime())
			n.Dir = folder
			deletedAt := now
			n.DeletedAt = &deletedAt
			pending = append(pending, pendingTrash{
				id: clean, folder: folder, index: i, content: renderNote(n),
			})
		}
	}

	// 先把回收站文件都写好（写失败则回滚已写的，原笔记与目录树保持不动），再移除原笔记文件
	written := make([]string, 0, len(pending))
	for _, p := range pending {
		if err := writeAtomic(s.trashPath(p.id), p.content); err != nil {
			for _, id := range written {
				_ = os.Remove(s.trashPath(id))
			}
			return 0, err
		}
		written = append(written, p.id)
	}
	for _, p := range pending {
		if err := os.Remove(s.notePath(p.id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, err
		}
	}

	// 更新 manifest：记录回收站归属、移除整棵子树的目录项
	if s.mf.Trash == nil {
		s.mf.Trash = map[string]*trashEntry{}
	}
	for _, p := range pending {
		s.mf.Trash[p.id] = &trashEntry{Folder: p.folder, Index: p.index}
	}
	for _, folder := range folders {
		delete(s.mf.Folders, folder)
	}
	if isTopDir(dirC) {
		s.mf.Roots, _ = removeStr(s.mf.Roots, dirC)
	} else if pe := s.mf.Folders[dirOf(dirC)]; pe != nil {
		pe.Dirs, _ = removeStr(pe.Dirs, dirC)
	}
	if err := s.saveManifestLocked(); err != nil {
		return 0, err
	}
	for _, p := range pending {
		s.idx.remove(p.id)
	}
	return len(pending), nil
}

// MoveDir 把目录移动到目标父目录的指定位置（原地即重排顺序）。返回新路径。
func (s *Store) MoveDir(path, parent string, index int) (string, error) {
	pathC, err := CleanDir(path)
	if err != nil {
		return "", err
	}
	parentC, err := CleanDir(parent)
	if err != nil {
		return "", err
	}
	if isRootDir(pathC) {
		return "", ErrInvalidDir
	}
	if pathC == parentC || strings.HasPrefix(parentC, pathC+"/") {
		return "", ErrInvalidDir
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pe, ok := s.mf.Folders[parentC]
	if !ok {
		return "", ErrInvalidDir
	}
	if _, ok := s.mf.Folders[pathC]; !ok {
		return "", ErrNotFound
	}
	oldParent := dirOf(pathC)
	if oldParent == parentC {
		dirs, found := removeStr(pe.Dirs, pathC)
		if !found {
			dirs = pe.Dirs
		}
		pe.Dirs = insertStr(dirs, clampIndex(index, len(dirs)), pathC)
		if err := s.saveManifestLocked(); err != nil {
			return "", err
		}
		return pathC, nil
	}
	newPath := parentC + "/" + baseOf(pathC)
	if _, exists := s.mf.Folders[newPath]; exists {
		return "", ErrConflict
	}
	if oldParent == "" {
		s.mf.Roots, _ = removeStr(s.mf.Roots, pathC)
	} else if oe := s.mf.Folders[oldParent]; oe != nil {
		oe.Dirs, _ = removeStr(oe.Dirs, pathC)
	}
	s.rewriteSubtreeLocked(pathC, newPath)
	pe = s.mf.Folders[parentC]
	pe.Dirs = insertStr(pe.Dirs, clampIndex(index, len(pe.Dirs)), newPath)
	if err := s.saveManifestLocked(); err != nil {
		return "", err
	}
	return newPath, nil
}

// MoveNote 把笔记移到目标目录的指定位置（同一目录即重排顺序）。index 按“移除后剩余列表”的下标计算。
func (s *Store) MoveNote(id, dir string, index int) (*Note, error) {
	clean, err := CleanID(id)
	if err != nil {
		return nil, err
	}
	dirC, err := CleanDir(dir)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.notePath(clean)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if _, err := s.ensureFolderEntryLocked(dirC); err != nil {
		return nil, err
	}
	oldDir := s.mf.folderFor(clean)
	if oe := s.mf.Folders[oldDir]; oe != nil {
		oe.Notes, _ = removeStr(oe.Notes, clean)
	}
	te := s.mf.Folders[dirC]
	te.Notes = insertStr(te.Notes, clampIndex(index, len(te.Notes)), clean)
	if err := s.saveManifestLocked(); err != nil {
		return nil, err
	}
	return s.readNoteUnlocked(clean)
}

func strSliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
