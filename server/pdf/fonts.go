package pdf

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"sync"

	// 内嵌字体文件（gzip 压缩后约 12MB，解压后常驻内存一份，只解一次）
	_ "embed"
)

// 内嵌字体：Noto Sans SC 的静态字重实例（wght 400 / 700）。
// 许可：SIL Open Font License 1.1，见 fonts/OFL.txt。
//
//go:embed fonts/NotoSansSC-Regular.ttf.gz
var fontRegularGZ []byte

//go:embed fonts/NotoSansSC-Bold.ttf.gz
var fontBoldGZ []byte

var (
	fontOnce sync.Once
	fontReg  []byte
	fontBold []byte
	fontErr  error
)

// loadFonts 解压并缓存内嵌字体。多次调用只解压一次，失败信息会被复用。
func loadFonts() (reg, bold []byte, err error) {
	fontOnce.Do(func() {
		reg, fontErr = gunzipBytes(fontRegularGZ, "NotoSansSC-Regular.ttf.gz")
		if fontErr != nil {
			return
		}
		bold, fontErr = gunzipBytes(fontBoldGZ, "NotoSansSC-Bold.ttf.gz")
		if fontErr != nil {
			return
		}
		fontReg, fontBold = reg, bold
	})
	if fontErr != nil {
		return nil, nil, fontErr
	}
	return fontReg, fontBold, nil
}

// gunzipBytes 解压内嵌字体数据。
func gunzipBytes(raw []byte, name string) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("解压内嵌字体 %s 失败: %w", name, err)
	}
	defer func() { _ = zr.Close() }()
	out, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("解压内嵌字体 %s 失败: %w", name, err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("内嵌字体 %s 内容为空", name)
	}
	return out, nil
}
