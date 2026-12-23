package store

import (
	"os"
	"time"
)

// SetNoteTimes 覆盖笔记的创建 / 更新时间（导入外部笔记时用于保留原文件时间）。
// 同时把磁盘文件 mtime 设为 updated 并刷新索引，保证列表排序与搜索时间一致。
func (s *Store) SetNoteTimes(id string, created, updated time.Time) (*Note, error) {
	clean, err := CleanID(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.readNoteUnlocked(clean)
	if err != nil {
		return nil, err
	}
	if !created.IsZero() {
		n.Created = created
	}
	if !updated.IsZero() {
		n.Updated = updated
	} else if !created.IsZero() {
		n.Updated = created
	}
	p := s.notePath(clean)
	if err := writeAtomic(p, renderNote(n)); err != nil {
		return nil, err
	}
	mt := n.Updated
	if mt.IsZero() {
		mt = time.Now()
	}
	_ = os.Chtimes(p, mt, mt)
	if err := s.indexNote(n, fileModTime(p, mt)); err != nil {
		return nil, err
	}
	return n, nil
}
