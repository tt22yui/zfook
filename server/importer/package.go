package importer

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/abemedia/go-cabinet"
)

// pkgFile 是 .onepkg（MS-CAB）里的一个文件条目。
type pkgFile struct {
	name string // 归一化后的包内路径（/ 分隔）
	file *cabinet.File
}

// onePackage 是一个已打开的 OneNote 包：只读了 CAB 头和目录项，条目内容按需流式解出。
type onePackage struct {
	rc    *cabinet.ReadCloser
	files []pkgFile
}

const (
	maxPkgEntryBytes = 256 << 20
	maxPkgTotalBytes = 512 << 20
)

// openPackage 打开 .onepkg 并列出目录项（不解压任何内容）。
// OneNote 的「导出 → OneNote 包」分两种：整个笔记本（含 .onetoc2）或单个分区（只有 .one），
// 后者 one2html 的 onepkg 解析器会拒收，所以这里自己看条目再分派。
func openPackage(p string) (*onePackage, error) {
	rc, err := cabinet.OpenReader(p)
	if err != nil {
		if errors.Is(err, cabinet.ErrFormat) {
			return nil, fmt.Errorf("不是有效的 OneNote 包（CAB）文件")
		}
		return nil, fmt.Errorf("解包失败：%v", err)
	}
	pkg := &onePackage{rc: rc}
	var total int64
	for _, f := range rc.Files {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		name = strings.TrimPrefix(path.Clean("/"+name), "/")
		if name == "" || name == "." || strings.HasPrefix(name, "../") {
			continue
		}
		total += int64(f.Size())
		if total > maxPkgTotalBytes {
			_ = rc.Close()
			return nil, fmt.Errorf("解包后总大小超过上限")
		}
		pkg.files = append(pkg.files, pkgFile{name: name, file: f})
	}
	if len(pkg.files) == 0 {
		_ = rc.Close()
		return nil, fmt.Errorf("包内没有任何文件")
	}
	return pkg, nil
}

// Close 关闭底层文件。
func (p *onePackage) Close() error {
	if p == nil || p.rc == nil {
		return nil
	}
	return p.rc.Close()
}

// HasTOC 判断包里是否有 .onetoc2（有则是整本笔记本，可整包交给 one2html）。
func (p *onePackage) HasTOC() bool {
	for _, f := range p.files {
		if strings.EqualFold(path.Ext(f.name), ".onetoc2") {
			return true
		}
	}
	return false
}

// Sections 返回包内所有 .one 条目（保持包内顺序）。
func (p *onePackage) Sections() []pkgFile {
	out := make([]pkgFile, 0, len(p.files))
	for _, f := range p.files {
		if strings.EqualFold(path.Ext(f.name), ".one") {
			out = append(out, f)
		}
	}
	return out
}

// Extract 把一个条目流式解到磁盘文件 dst（不整条读进内存）。
func (p *onePackage) Extract(f pkgFile, dst string) error {
	if f.file == nil {
		return fmt.Errorf("条目无效")
	}
	if int64(f.file.Size()) > maxPkgEntryBytes {
		return fmt.Errorf("包内文件 %s 过大", f.name)
	}
	rc, err := f.file.Open()
	if err != nil {
		return fmt.Errorf("解包 %s 失败：%v", f.name, err)
	}
	defer func() { _ = rc.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(out, io.LimitReader(rc, maxPkgEntryBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("读取包内文件 %s 失败：%v", f.name, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	if n > maxPkgEntryBytes {
		_ = os.Remove(dst)
		return fmt.Errorf("包内文件 %s 过大", f.name)
	}
	return nil
}
