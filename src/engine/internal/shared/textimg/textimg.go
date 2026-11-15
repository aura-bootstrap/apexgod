package textimg

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// ExtractTTF 从 TTC（TrueType Collection）提取第 index 个子字体为独立 TTF。
// TTC 目录中表偏移为绝对偏移，需重建相对偏移。
func ExtractTTF(ttc []byte, index int) ([]byte, error) {
	if len(ttc) < 12 || string(ttc[:4]) != "ttcf" {
		return nil, fmt.Errorf("不是 TTC 文件")
	}
	numFonts := int(binary.BigEndian.Uint32(ttc[8:12]))
	if index < 0 || index >= numFonts {
		return nil, fmt.Errorf("子字体索引 %d 越界（共 %d 个）", index, numFonts)
	}
	off := int(binary.BigEndian.Uint32(ttc[12+index*4 : 16+index*4]))
	if off+12 > len(ttc) {
		return nil, fmt.Errorf("子字体偏移越界")
	}
	sfntVersion := binary.BigEndian.Uint32(ttc[off : off+4])
	numTables := int(binary.BigEndian.Uint16(ttc[off+4 : off+6]))
	type rec struct {
		tag [4]byte
		sum uint32
		off uint32
		len uint32
	}
	var recs []rec
	for i := 0; i < numTables; i++ {
		p := off + 12 + i*16
		if p+16 > len(ttc) {
			return nil, fmt.Errorf("表目录越界")
		}
		var r rec
		copy(r.tag[:], ttc[p:p+4])
		r.sum = binary.BigEndian.Uint32(ttc[p+4 : p+8])
		r.off = binary.BigEndian.Uint32(ttc[p+8 : p+12])
		r.len = binary.BigEndian.Uint32(ttc[p+12 : p+16])
		if int(r.off)+int(r.len) > len(ttc) {
			return nil, fmt.Errorf("表 %s 数据越界", r.tag)
		}
		recs = append(recs, r)
	}
	// 新文件布局：12 头 + 16×numTables 目录 + 各表数据（4 字节对齐）
	headerSize := 12 + 16*numTables
	total := headerSize
	for _, r := range recs {
		total += pad4(int(r.len))
	}
	out := make([]byte, total)
	binary.BigEndian.PutUint32(out[0:4], sfntVersion)
	binary.BigEndian.PutUint16(out[4:6], uint16(numTables))
	copy(out[6:12], ttc[off+6:off+12]) // searchRange/entrySelector/rangeShift 原样
	pos := headerSize
	for i, r := range recs {
		p := 12 + i*16
		copy(out[p:p+4], r.tag[:])
		sum := r.sum
		if string(r.tag[:]) == "head" {
			sum = 0 // checkSumAdjustment 在新文件里失配，置 0（渲染器不校验）
		}
		binary.BigEndian.PutUint32(out[p+4:p+8], sum)
		binary.BigEndian.PutUint32(out[p+8:p+12], uint32(pos))
		binary.BigEndian.PutUint32(out[p+12:p+16], r.len)
		copy(out[pos:pos+int(r.len)], ttc[r.off:r.off+r.len])
		pos += pad4(int(r.len))
	}
	return out, nil
}

func pad4(n int) int { return (n + 3) &^ 3 }

// FallbackFont 未显式指定字体时的解析链:fontsDir 内任一真实字体(文件名排序首个)
// → fallback → Windows 系统雅黑;全部缺失返回空串。
// 依赖检查与出片渲染共用此链,避免检查用的字体与出片用的字体不是同一个。
func FallbackFont(fontsDir, fallback string) string {
	if entries, err := os.ReadDir(fontsDir); err == nil {
		var names []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			switch strings.ToLower(filepath.Ext(e.Name())) {
			case ".ttf", ".ttc", ".otf":
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		if len(names) > 0 {
			return filepath.Join(fontsDir, names[0])
		}
	}
	for _, candidate := range []string{fallback, `C:\Windows\Fonts\msyh.ttc`} {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

// parsedFonts 按路径缓存解析后的字体(渲染每版本一次,并发版本共享)。
var parsedFonts sync.Map // map[string]*opentype.Font

func parseFont(fontPath string) (*opentype.Font, error) {
	if fontPath == "" {
		return nil, errors.New("未解析到可用字体(fonts/ 目录与系统字体均缺失)")
	}
	if f, ok := parsedFonts.Load(fontPath); ok {
		return f.(*opentype.Font), nil
	}
	data, err := os.ReadFile(fontPath)
	if err != nil {
		return nil, err
	}
	if len(data) >= 4 && string(data[:4]) == "ttcf" {
		data, err = ExtractTTF(data, 0)
		if err != nil {
			return nil, err
		}
	}
	f, err := opentype.Parse(data)
	if err != nil {
		return nil, err
	}
	parsedFonts.Store(fontPath, f)
	return f, nil
}

// LoadFace 加载字体文件（TTF 或 TTC 第 0 子字体）并创建指定字号的 Face。
func LoadFace(fontPath string, size float64) (font.Face, error) {
	f, err := parseFont(fontPath)
	if err != nil {
		return nil, err
	}
	return opentype.NewFace(f, &opentype.FaceOptions{
		Size: size, DPI: 72, Hinting: font.HintingFull,
	})
}

// ParseColor 解析 "white" / "0xRRGGBB" / "#RRGGBB"。
func ParseColor(s string) color.RGBA {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "white") {
		return color.RGBA{255, 255, 255, 255}
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "#")
	if len(s) != 6 {
		return color.RGBA{255, 255, 255, 255}
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return color.RGBA{255, 255, 255, 255}
	}
	return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}
}

// contrastColor 按填充色亮度选高对比描边色(亮字配黑边,暗字配白边)。
func contrastColor(fg color.RGBA) color.RGBA {
	lum := 0.299*float64(fg.R) + 0.587*float64(fg.G) + 0.114*float64(fg.B)
	if lum > 140 {
		return color.RGBA{0, 0, 0, 255}
	}
	return color.RGBA{255, 255, 255, 255}
}

// Render 渲染文字为透明 PNG,语义对齐 PIL 版:
// 画布 = 文字墨迹宽高 + 6px padding ×2。
// stroke>0 时以对比色全方向偏移绘底(替代阴影);bold 时填充色十字叠绘加粗;
// 两者皆无时保留 1px 偏移阴影 (0,0,0,140) 在 (pad+1,pad+1)。
func Render(text string, size int, fg color.RGBA, fontPath, outPath string, bold bool, stroke float64) (int, int, error) {
	face, err := LoadFace(fontPath, float64(size))
	if err != nil {
		return 0, 0, err
	}
	defer face.Close()
	bounds, _ := font.BoundString(face, text)
	tw := (bounds.Max.X - bounds.Min.X).Ceil()
	th := (bounds.Max.Y - bounds.Min.Y).Ceil()
	if tw <= 0 || th <= 0 {
		return 0, 0, fmt.Errorf("文本测量为空")
	}
	sw := int(stroke + 0.5)
	if sw < 0 {
		sw = 0
	}
	if sw > 6 {
		sw = 6
	}
	const pad = 6
	img := image.NewRGBA(image.Rect(0, 0, tw+pad*2, th+pad*2))
	draw := func(dx, dy int, c color.RGBA) {
		d := &font.Drawer{
			Dst:  img,
			Src:  image.NewUniform(c),
			Face: face,
			Dot: fixed.Point26_6{
				X: fixed.I(pad+dx) - bounds.Min.X,
				Y: fixed.I(pad+dy) - bounds.Min.Y,
			},
		}
		d.DrawString(text)
	}
	if sw > 0 {
		sc := contrastColor(fg)
		for dx := -sw; dx <= sw; dx++ {
			for dy := -sw; dy <= sw; dy++ {
				if dx == 0 && dy == 0 {
					continue
				}
				draw(dx, dy, sc)
			}
		}
	} else {
		draw(1, 1, color.RGBA{0, 0, 0, 140}) // 阴影
	}
	draw(0, 0, fg)
	if bold {
		draw(1, 0, fg)
		draw(0, 1, fg)
	}
	f, err := os.Create(outPath)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return 0, 0, err
	}
	return tw + pad*2, th + pad*2, nil
}
