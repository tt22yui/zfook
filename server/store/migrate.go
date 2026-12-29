package store

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// needsMigration 判断数据目录是否是旧的“真实目录层级 + 路径型 ID”结构。
// 新结构下：/data/notes 只有扁平的 <雪花ID>.md，没有 inbox 目录，.trash 只有扁平的 <雪花ID>.md。
func needsMigration(root string) bool {
	if hasLegacyTree(filepath.Join(root, "inbox"), false) {
		return true
	}
	if hasLegacyTree(filepath.Join(root, NotesDirName), true) {
		return true
	}
	if entries, err := os.ReadDir(filepath.Join(root, TrashDirName)); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				return true
			}
		}
	}
	return false
}

// hasLegacyTree 判断目录下是否有旧结构内容。
// topIsNotes=true 时 notes 目录里出现子目录或非雪花 ID 的 .md 都算旧结构。
func hasLegacyTree(dir string, topIsNotes bool) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if topIsNotes {
				return true
			}
			// 旧 inbox 下有子目录（如 inbox/技术）
			return true
		}
		if !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		if topIsNotes {
			id := strings.TrimSuffix(e.Name(), ".md")
			if !isSnowID(id) {
				return true
			}
		} else {
			// inbox 下出现 .md 一定是旧的
			return true
		}
	}
	return false
}

// migrateLegacy 把旧结构（inbox/notes 真实目录 + 路径型 ID）迁移到扁平雪花 ID 存储。
// 产物路径直接是 root/...（与 migrateRootSchema 产出同一种结构，不需要二次前缀化）。
// 调用方需已把 s.mf 初始化为 newManifest()；迁移结束后由 Open 统一 reconcile + 保存。
func (s *Store) migrateLegacy() error {
	// 先迁移 notes（新扁平文件也落在 notes 下），再迁移 inbox，
	// 否则先搬进 notes 的 inbox 笔记会被第二步当成旧笔记再搬一次。
	for _, top := range []string{NotesDirName, "inbox"} {
		base := filepath.Join(s.Root, top)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		dirs, notesPerDir, err := collectLegacy(base)
		if err != nil {
			return err
		}
		sort.Strings(dirs)
		for _, rel := range dirs {
			full := RootDir + "/" + joinRel(top, rel)
			if _, err := s.ensureFolderEntryLocked(full); err != nil {
				return err
			}
		}
		dirKeys := make([]string, 0, len(notesPerDir))
		for d := range notesPerDir {
			dirKeys = append(dirKeys, d)
		}
		sort.Strings(dirKeys)
		for _, rel := range dirKeys {
			folder := RootDir + "/" + joinRel(top, rel)
			if _, ok := s.mf.Folders[folder]; !ok {
				if _, err := s.ensureFolderEntryLocked(folder); err != nil {
					return err
				}
			}
			files := notesPerDir[rel]
			sort.Strings(files)
			fe := s.mf.Folders[folder]
			for _, name := range files {
				src := filepath.Join(base, filepath.FromSlash(rel), name)
				id, err := s.allocIDLocked()
				if err != nil {
					return err
				}
				dst := s.notePath(id)
				if err := os.Rename(src, dst); err != nil {
					raw, rerr := os.ReadFile(src)
					if rerr != nil {
						return err
					}
					if werr := writeAtomic(dst, raw); werr != nil {
						return werr
					}
					_ = os.Remove(src)
				}
				fe.Notes = append(fe.Notes, id)
			}
		}
		removeEmptyTree(base)
		if top == "inbox" {
			_ = os.Remove(base)
		}
	}
	return s.migrateLegacyTrash()
}

func joinRel(top, rel string) string {
	if rel == "." || rel == "" {
		return top
	}
	return top + "/" + filepath.ToSlash(rel)
}

// collectLegacy 递归收集 base 下所有 .md 文件，按相对目录分组（base 自身的 rel 为 "."）。
func collectLegacy(base string) ([]string, map[string][]string, error) {
	dirs := make([]string, 0)
	notes := map[string][]string{}
	var walk func(abs, rel string) error
	walk = func(abs, rel string) error {
		entries, err := os.ReadDir(abs)
		if err != nil {
			return err
		}
		dirs = append(dirs, rel)
		for _, e := range entries {
			if e.IsDir() {
				if strings.HasPrefix(e.Name(), ".") {
					continue
				}
				childRel := e.Name()
				if rel != "." && rel != "" {
					childRel = rel + "/" + e.Name()
				}
				if err := walk(filepath.Join(abs, e.Name()), childRel); err != nil {
					return err
				}
				continue
			}
			if strings.HasSuffix(e.Name(), ".md") {
				notes[rel] = append(notes[rel], e.Name())
			}
		}
		return nil
	}
	if err := walk(base, "."); err != nil {
		return nil, nil, err
	}
	return dirs, notes, nil
}

// migrateLegacyTrash 把旧回收站 .trash/<原路径>.md 迁移为扁平的 .trash/<雪花ID>.md，
// 并按原路径记录目录归属（恢复时回到原目录顶部）。
func (s *Store) migrateLegacyTrash() error {
	trashRoot := filepath.Join(s.Root, TrashDirName)
	if _, err := os.Stat(trashRoot); err != nil {
		return nil
	}
	type item struct {
		path   string
		folder string
	}
	items := make([]item, 0)
	dirs := make([]string, 0)
	err := filepath.WalkDir(trashRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == trashRoot {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			dirs = append(dirs, p)
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		rel, err := filepath.Rel(trashRoot, p)
		if err != nil {
			return nil
		}
		oldID := filepath.ToSlash(rel)
		if _, err := CleanID(oldID); err == nil {
			// 已是新格式（扁平的雪花 ID 文件），跳过
			return nil
		}
		folder := RootDir
		if d0 := dirOf(oldID); d0 != "" {
			if c, err := cleanLegacyPath(d0); err == nil {
				folder = RootDir + "/" + c
			}
		}
		items = append(items, item{path: p, folder: folder})
		return nil
	})
	if err != nil {
		return err
	}
	for _, it := range items {
		id, err := s.allocIDLocked()
		if err != nil {
			return err
		}
		dst := s.trashPath(id)
		if err := os.Rename(it.path, dst); err != nil {
			raw, rerr := os.ReadFile(it.path)
			if rerr != nil {
				return err
			}
			if werr := writeAtomic(dst, raw); werr != nil {
				return werr
			}
			_ = os.Remove(it.path)
		}
		if s.mf.Trash == nil {
			s.mf.Trash = map[string]*trashEntry{}
		}
		s.mf.Trash[id] = &trashEntry{Folder: it.folder, Index: 0}
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		_ = os.Remove(d)
	}
	return nil
}

// removeEmptyTree 自深到浅删除 root 下的空子目录（保留 root 本身）。
func removeEmptyTree(root string) {
	dirs := make([]string, 0)
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && p != root {
			dirs = append(dirs, p)
		}
		return nil
	})
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		_ = os.Remove(d)
	}
}
