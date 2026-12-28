package store

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ImportsDirName 是导入任务目录名（<data>/.imports/<jobId>/…），由 api 层的导入管理器读写。
const ImportsDirName = ".imports"

// ImportsRoot 返回导入任务目录的绝对路径（<data>/.imports）。
func (s *Store) ImportsRoot() string {
	return filepath.Join(s.Root, ImportsDirName)
}

// ImportNote 是批量导入里的一篇笔记（正文 + 元信息）。
// Created / Updated 非零时作为笔记时间写入（保留源文件时间），零值则用当前时间。
type ImportNote struct {
	Dir     string
	Title   string
	Content string
	Tags    []string
	Created time.Time
	Updated time.Time
}

// ImportNotes 批量落盘导入的笔记。一次写锁内完成：确保目录存在、分配 ID、逐篇写文件、
// manifest 只保存一次、逐篇刷新索引。单篇失败只影响该篇（对应 err 非 nil，note 为 nil）。
// 同目录同标题的冲突由调用方（导入层）先算好最终标题再传入，这里不做去重。
func (s *Store) ImportNotes(list []ImportNote) ([]*Note, []error) {
	notes := make([]*Note, len(list))
	errs := make([]error, len(list))
	if len(list) == 0 {
		return notes, errs
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	manifestChanged := false
	// 每个目录本批新增的 ID（按入参顺序），循环结束后整批插到目录顶部
	perDir := map[string][]string{}
	dirOrder := make([]string, 0, 4)
	indexed := make([]*Note, 0, len(list))

	for i := range list {
		it := list[i]
		dir := strings.Trim(strings.ReplaceAll(strings.TrimSpace(it.Dir), "\\", "/"), "/")
		if dir == "" {
			dir = "inbox"
		}
		dirC, err := CleanDir(dir)
		if err != nil {
			errs[i] = err
			continue
		}
		if strings.TrimSpace(it.Content) == "" {
			errs[i] = ErrEmptyNote
			continue
		}
		if changed, err := s.ensureFolderEntryLocked(dirC); err != nil {
			errs[i] = err
			continue
		} else if changed {
			manifestChanged = true
		}
		id, err := s.allocIDLocked()
		if err != nil {
			errs[i] = err
			continue
		}
		title := cleanTitle(it.Title)
		if title == "" {
			title = DeriveTitle(it.Content)
		}
		created := it.Created
		updated := it.Updated
		if created.IsZero() {
			created = now
		}
		if updated.IsZero() {
			updated = created
		}
		content := strings.ReplaceAll(it.Content, "\r\n", "\n")
		n := &Note{
			ID:      id,
			Dir:     dirC,
			Title:   title,
			Content: content,
			Tags:    ExtractTags(content, it.Tags),
			Created: created,
			Updated: updated,
		}
		p := s.notePath(id)
		if err := writeAtomic(p, renderNote(n)); err != nil {
			errs[i] = err
			continue
		}
		// 保留源文件时间：磁盘 mtime 与索引一起对齐，列表排序/搜索时间才一致
		if !it.Created.IsZero() || !it.Updated.IsZero() {
			_ = os.Chtimes(p, updated, updated)
		}
		if perDir[dirC] == nil {
			dirOrder = append(dirOrder, dirC)
		}
		perDir[dirC] = append(perDir[dirC], id)
		notes[i] = n
		manifestChanged = true
		indexed = append(indexed, n)
	}

	if manifestChanged {
		for _, dirC := range dirOrder {
			fe := s.mf.Folders[dirC]
			if fe == nil {
				continue
			}
			ids := perDir[dirC]
			if len(ids) == 0 {
				continue
			}
			// 整批插到目录顶部并保持批内顺序（第一篇在最上面）
			fe.Notes = append(append([]string{}, ids...), fe.Notes...)
		}
		if err := s.saveManifestLocked(); err != nil {
			// manifest 写失败：磁盘文件已落盘，下次启动的 reconcile 会把它们补回目录树，
			// 但这批笔记的目录归属可能丢，所以把错误回传给调用方。
			for i, n := range notes {
				if n != nil && errs[i] == nil {
					errs[i] = err
				}
			}
			return notes, errs
		}
	}
	for _, n := range indexed {
		if err := s.indexNote(n, fileModTime(s.notePath(n.ID), n.Updated)); err != nil {
			// 索引只是可重建的缓存：写失败不影响笔记本身，启动时 syncIndexLocked 会补上
			log.Printf("zfook: 更新索引失败（%s）: %v", n.ID, err)
		}
	}
	return notes, errs
}

// ReorderFolderNotes 把各目录里指定的笔记按给定顺序排到目录最前，其余笔记保持原有相对顺序。
// 导入按批落盘时每批都会插到目录顶部（后一批会盖到前一批上面），同一目录跨多批时顺序会颠倒；
// 落盘结束后用这里按解析顺序收口一次。不在该目录里的 id 与重复 id 忽略。
func (s *Store) ReorderFolderNotes(orders map[string][]string) error {
	if len(orders) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for dir, ids := range orders {
		dirC, err := CleanDir(dir)
		if err != nil {
			continue
		}
		fe := s.mf.Folders[dirC]
		if fe == nil || len(fe.Notes) == 0 || len(ids) == 0 {
			continue
		}
		inDir := make(map[string]bool, len(fe.Notes))
		for _, id := range fe.Notes {
			inDir[id] = true
		}
		picked := make(map[string]bool, len(ids))
		head := make([]string, 0, len(ids))
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" || picked[id] || !inDir[id] {
				continue
			}
			picked[id] = true
			head = append(head, id)
		}
		if len(head) == 0 {
			continue
		}
		next := make([]string, 0, len(fe.Notes))
		next = append(next, head...)
		for _, id := range fe.Notes {
			if !picked[id] {
				next = append(next, id)
			}
		}
		if !sameStrings(next, fe.Notes) {
			fe.Notes = next
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.saveManifestLocked()
}

func sameStrings(a, b []string) bool {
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
