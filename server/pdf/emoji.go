// emoji.go —— PDF 里「原样」渲染 emoji。
//
// 字库里没有 emoji 字形（Noto Sans SC 只覆盖正文用字），而 fpdf 生成 CID 字体映射时
// 又会因 r > 0xFFFF 的码位越界 panic，所以 emoji 不再走文字通道，改成贴一张小位图：
// 词元化阶段把 emoji grapheme cluster 识别出来（见 inline.go 的 buildTokens），
// 绘制阶段用 fpdf 的 ImageOptions 贴 Twemoji 72x72 PNG。
//
// 图形资源：Twemoji（https://github.com/jdecked/twemoji），
// Copyright 2020 Twitter, Inc and other contributors，图形部分按 CC-BY 4.0 授权，
// 见同目录下的 emoji/LICENSE-GRAPHICS。内嵌在二进制里，运行时不联网、不读外部文件。
package pdf

import (
	"bytes"
	"embed"
	"strconv"
	"strings"
	"sync"

	"github.com/go-pdf/fpdf"
)

// emojiAssets 内嵌全部 emoji 位图（文件名即 Twemoji 的资源名，例如 1f600.png）。
//
//go:embed emoji/*.png
var emojiAssets embed.FS

const (
	// emojiDir 内嵌资源目录前缀。
	emojiDir = "emoji/"
	// emojiWidthRatio emoji 宽度 / 字号（1em × 1.12，比正文略大一丁点，视觉上才不显小）。
	emojiWidthRatio = 1.12
	// emojiImgPrefix fpdf 里注册图片用的名字前缀（附件图片用的是 img1、img2…，避免撞名）。
	emojiImgPrefix = "em-"
)

// 变体选择符：决定同一个码位按「文字形态」还是「emoji 形态」显示。
const (
	vsText   = 0xFE0E // 文字形态
	vsEmoji  = 0xFE0F // emoji 形态
	zwj      = 0x200D // 零宽连接符（组合 emoji 用）
	keycapMd = 0x20E3 // 键帽组合符（1️⃣ 之类）
)

// emojiIndex 把内嵌资源名建成查表索引（首次用到时才构建）。
type emojiIndex struct {
	names    map[string]struct{} // 全部资源名（不带 .png）
	stripped map[string]string   // 去掉变体选择符后的名字 → 资源名
}

var (
	emojiIndexOnce sync.Once
	emojiIdx       emojiIndex
)

// emojiIndexLoad 扫描内嵌资源目录，建立名字索引。
func emojiIndexLoad() *emojiIndex {
	emojiIndexOnce.Do(func() {
		entries, err := emojiAssets.ReadDir("emoji")
		if err != nil {
			emojiIdx = emojiIndex{names: map[string]struct{}{}, stripped: map[string]string{}}
			return
		}
		names := make(map[string]struct{}, len(entries))
		stripped := make(map[string]string, len(entries))
		for _, e := range entries {
			n := e.Name()
			if !strings.HasSuffix(n, ".png") {
				continue
			}
			key := strings.TrimSuffix(n, ".png")
			names[key] = struct{}{}
			// 资源名里可能带 fe0f（例如 1f3f3-fe0f-200d-1f308）：
			// 用「去掉变体选择符的名字」做第二重索引，两个方向都能对上。
			if s := stripVSKey(key); s != "" && s != key {
				if prev, ok := stripped[s]; !ok || key < prev {
					stripped[s] = key
				}
			}
		}
		emojiIdx = emojiIndex{names: names, stripped: stripped}
	})
	return &emojiIdx
}

// stripVSKey 把「码位-码位」形式的名字里代表变体选择符的段去掉。
func stripVSKey(key string) string {
	parts := strings.Split(key, "-")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		v, err := strconv.ParseInt(p, 16, 32)
		if err != nil {
			// 解析不出来就原样保留，别把名字改坏
			out = append(out, p)
			continue
		}
		if v == vsEmoji || v == vsText {
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, "-")
}

// emojiKey 把一组码位转成 Twemoji 资源名：小写十六进制、无前导零、用 - 连接。
func emojiKey(rs []rune) string {
	var b strings.Builder
	for i, r := range rs {
		if i > 0 {
			b.WriteByte('-')
		}
		b.WriteString(strconv.FormatInt(int64(r), 16))
	}
	return b.String()
}

// isEmojiRune 判断单个码位是否「本身就是 emoji」。
//
// 只覆盖 emoji 区块（1F000+ 与 Misc Symbols / Dingbats 一带），
// 刻意不含 © ® ™ → ↔ ▪ ①② 这类默认文字形态、正文里当中性符号用的字符：
// 单码位时它们继续走文字通道（保持原有排版），只有显式带 U+FE0F 才当 emoji。
func isEmojiRune(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF: // 主要 emoji 区（含国旗 1F1E6-1F1FF、肤色修饰 1F3FB-1F3FF）
		return true
	case r >= 0x2600 && r <= 0x27BF: // 杂项符号 + 装饰符号（☀ ✅ ✨ ✂ 之类）
		return true
	case r == 0x231A || r == 0x231B: // ⌚ ⌛
		return true
	case r == 0x23CF || (r >= 0x23E9 && r <= 0x23F3) || (r >= 0x23F8 && r <= 0x23FA): // ⏩ ⏸ 等
		return true
	case r == 0x2B1B || r == 0x2B1C || r == 0x2B50 || r == 0x2B55: // ⬛ ⬜ ⭐ ⭕
		return true
	}
	return false
}

// emojiAssetName 把一个 grapheme cluster 解析成 Twemoji 资源名（不带 .png）。
// 认不出来返回 ""（调用方按普通文字处理，非 BMP 的再由 sanitizeText 丢掉）。
//
// 候选顺序：原始名字 → 去掉变体选择符的名字 → 去选择符索引（处理名字里必须带 fe0f 的组合）。
func emojiAssetName(cluster string) string {
	if cluster == "" {
		return ""
	}
	rs := []rune(cluster)
	if len(rs) == 1 {
		// 单码位必须是 emoji 区字符，否则当普通文字（见 isEmojiRune 的说明）
		if !isEmojiRune(rs[0]) {
			return ""
		}
	} else {
		// 组合序列里出现 U+FE0E（显式要求文字形态）就别转图
		for _, r := range rs {
			if r == vsText {
				return ""
			}
		}
		// 组合序列至少要有个 emoji 味儿：带 ZWJ / 键帽 / 变体选择符 / 肤色修饰，或者含 emoji 区码位
		if !isEmojiSequence(rs) {
			return ""
		}
	}
	idx := emojiIndexLoad()
	key := emojiKey(rs)
	if _, ok := idx.names[key]; ok {
		return key
	}
	stripped := stripVSKey(key)
	if stripped == "" {
		return ""
	}
	if _, ok := idx.names[stripped]; ok {
		return stripped
	}
	if asset, ok := idx.stripped[stripped]; ok {
		return asset
	}
	return ""
}

// isEmojiSequence 判断一个多码位 cluster 是否值得去查 emoji 表。
// 纯文字的组合（例如 e + 组合重音符）不该被当成 emoji。
func isEmojiSequence(rs []rune) bool {
	for _, r := range rs {
		switch {
		case r == zwj || r == vsEmoji || r == keycapMd:
			return true
		case r >= 0x1F3FB && r <= 0x1F3FF: // 肤色修饰
			return true
		case r >= 0xE0020 && r <= 0xE007F: // 国旗 / 标签序列的 tag 字符
			return true
		case isEmojiRune(r):
			return true
		}
	}
	return false
}

// mayContainEmoji 快速判断一段文本有没有可能需要走 emoji 切分：纯 ASCII 直接跳过。
func mayContainEmoji(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return true
		}
	}
	return false
}

// emojiWidth 一个 emoji 在给定字号下的绘制宽度（mm）。宽高相等（Twemoji 是正方形）。
func (r *renderer) emojiWidth(size float64) float64 {
	w := pt2mm(size) * emojiWidthRatio
	if w < 0.05 {
		w = 0.05
	}
	return w
}

// emojiImage 按需读取并注册一张 emoji 位图，返回 fpdf 里的资源名。
// 同一个 emoji 在一次渲染里只注册一次；读不到或 fpdf 解析失败返回 ""（跳过绘制）。
func (r *renderer) emojiImage(name string) string {
	if name == "" {
		return ""
	}
	if r.emojiImgs == nil {
		r.emojiImgs = make(map[string]bool, 16)
	}
	imgName := emojiImgPrefix + name
	if r.emojiImgs[name] {
		return imgName
	}
	data, err := emojiAssets.ReadFile(emojiDir + name + ".png")
	if err != nil || len(data) == 0 {
		r.emojiImgs[name] = false
		return ""
	}
	// fpdf 的错误是粘性的：先用一次性文档试注册，确认这张 PNG 能解析，
	// 免得一张坏图把整份 PDF 都带成 500。
	probe := fpdf.New("P", "mm", "A4", "")
	probe.RegisterImageOptionsReader("probe", fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(data))
	if probe.Error() != nil {
		r.emojiImgs[name] = false
		return ""
	}
	info := r.pdf.RegisterImageOptionsReader(imgName, fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(data))
	if info == nil || r.pdf.Error() != nil {
		r.emojiImgs[name] = false
		return ""
	}
	r.emojiImgs[name] = true
	return imgName
}

// drawEmoji 在当前行盒 [y, y+lh] 内贴一张 emoji 位图（左上角 x，边长 w，不推进游标）。
// 垂直位置按「贴近文字基线」算，并且夹在行盒内：不抬高行高、不越过版心底边。
func (r *renderer) drawEmoji(name string, x, y, w float64, size float64, o lineOpts) {
	imgName := r.emojiImage(name)
	if imgName == "" {
		return
	}
	if w <= 0 {
		w = r.emojiWidth(size)
	}
	// 行盒高度不够（极端字号组合）时按行盒高度缩，宁可小一点也不越界
	if o.lh > 0 && w > o.lh {
		w = o.lh
	}
	// 基线：与 CellFormat 一致（0.5*lh + 0.3*字号），emoji 再往下压 0.1em 当作 descent
	baseline := y + 0.5*o.lh + 0.3*pt2mm(size)
	top := baseline + pt2mm(size)*0.10 - w
	if top < y {
		top = y
	}
	if maxTop := y + o.lh - w; top > maxTop {
		top = maxTop
	}
	if top < y {
		top = y
	}
	if top+w > r.bottom {
		return // 兜底：绝不越过版心底边
	}
	r.pdf.ImageOptions(imgName, x, top, w, w, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")
	r.noteBottom(top + w)
}
