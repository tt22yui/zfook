package importer

import (
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/abemedia/go-cabinet"
)

// pkgEntry 是 .onepkg（MS-CAB）里的一个文件。
type pkgEntry struct {
	name string
	data []byte
}

const (
	maxPkgEntryBytes = 256 << 20
	maxPkgTotalBytes = 512 << 20
)

// extractPackage 解开 OneNote 包（.onepkg 本质是 Microsoft CAB 压缩包），返回其中文件。
// OneNote 的「导出 → OneNote 包」分两种：整个笔记本（含 .onetoc2）或单个分区（只有 .one），
// 后者 one2html 的 onepkg 解析器会拒收，所以这里自己解包后再分派。
func extractPackage(data []byte) ([]pkgEntry, error) {
	if len(data) < 8 || string(data[:4]) != "MSCF" {
		return nil, fmt.Errorf("不是有效的 OneNote 包（CAB）文件")
	}
	r, err := cabinet.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("解包失败：%v", err)
	}
	var out []pkgEntry
	total := 0
	for _, f := range r.Files {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		name = strings.TrimPrefix(path.Clean("/"+name), "/")
		if name == "" || name == "." || strings.HasPrefix(name, "../") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("解包 %s 失败：%v", f.Name, err)
		}
		b, err := io.ReadAll(io.LimitReader(rc, maxPkgEntryBytes+1))
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("读取包内文件 %s 失败：%v", f.Name, err)
		}
		if len(b) > maxPkgEntryBytes {
			return nil, fmt.Errorf("包内文件 %s 过大", f.Name)
		}
		total += len(b)
		if total > maxPkgTotalBytes {
			return nil, fmt.Errorf("解包后总大小超过上限")
		}
		out = append(out, pkgEntry{name: name, data: b})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("包内没有任何文件")
	}
	return out, nil
}
