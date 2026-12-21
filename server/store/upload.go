package store

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	ErrUnsupportedUpload = errors.New("unsupported file type")
	ErrEmptyUpload       = errors.New("empty upload")
	// ErrUploadTooLarge 图片超过单文件上限（20MB）。与「格式不支持」区分开，
	// 否则用户传一张 22MB 的合法 PNG 会被提示「只支持 png / jpg / gif / webp」。
	ErrUploadTooLarge = errors.New("upload too large")
)

// maxUploadBytes 单张图片的体积上限。
const maxUploadBytes = 20 << 20

// SaveUpload 把图片存进 attachments/YYYY/MM/<random>.<ext>，返回可在浏览器访问的 URL。
func (s *Store) SaveUpload(origName string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", ErrEmptyUpload
	}
	if len(data) > maxUploadBytes {
		return "", ErrUploadTooLarge
	}
	ct := http.DetectContentType(data)
	extByMime := map[string]string{
		"image/png":  ".png",
		"image/jpeg": ".jpg",
		"image/gif":  ".gif",
		"image/webp": ".webp",
	}
	ext, ok := extByMime[ct]
	if !ok {
		return "", ErrUnsupportedUpload
	}
	now := time.Now()
	dir := filepath.Join(s.Root, AttachmentsDirName, now.Format("2006"), now.Format("01"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%s%s", now.Format("150405"), randomBase36(6), ext)
	p := filepath.Join(dir, name)
	if err := writeAtomic(p, data); err != nil {
		return "", err
	}
	return "/attachments/" + now.Format("2006") + "/" + now.Format("01") + "/" + name, nil
}

// AttachmentsRoot 返回附件目录的绝对路径。
func (s *Store) AttachmentsRoot() string {
	return filepath.Join(s.Root, AttachmentsDirName)
}

// IsImageName 判断文件名是否像图片（给 /attachments 静态服务做白名单）。
func IsImageName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}
