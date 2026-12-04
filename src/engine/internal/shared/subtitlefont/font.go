package subtitlefont

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/internal/shared/textimg"
)

type Asset struct {
	ID       string
	File     string
	Path     string
	SHA256   string
	Family   string
	Bold     bool
	SubFont  int
	Revision string
	Font     *opentype.Font
}

type manifestEntry struct {
	ID       string `json:"id"`
	File     string `json:"file"`
	SHA256   string `json:"sha256"`
	Bytes    int64  `json:"size"`
	Family   string `json:"family"`
	Name     string `json:"name"`
	SubFont  int    `json:"subfont"`
	Revision string `json:"revision"`
}

type manifestDocument struct {
	Fonts []manifestEntry `json:"fonts"`
}

func ResolveInstalled(runtimeManifestPath, sourceManifestPath, id string) (Asset, error) {
	assets, err := assetclient.Load(runtimeManifestPath)
	if err != nil {
		return Asset{}, err
	}
	return Resolve(sourceManifestPath, assets.FontsDir, id)
}

func Resolve(assetManifestPath, fontsDir, id string) (Asset, error) {
	id = strings.TrimSpace(id)
	if id == "" || filepath.Base(id) != id || id == "." || id == ".." {
		return Asset{}, fmt.Errorf("非法字体 ID %q", id)
	}
	assets, err := loadManifest(assetManifestPath)
	if err != nil {
		return Asset{}, err
	}
	entry, ok := assets[id]
	if !ok {
		return Asset{}, fmt.Errorf("字体 %q 未登记在资源清单", id)
	}
	file := entry.File
	if file == "" {
		file = id
	}
	if filepath.Base(file) != file || file == "." || file == ".." {
		return Asset{}, fmt.Errorf("字体 %q 的资源路径越界", id)
	}
	path := filepath.Join(fontsDir, file)
	info, err := os.Stat(path)
	if err != nil {
		return Asset{}, fmt.Errorf("字体 %q 文件缺失: %w", id, err)
	}
	if entry.Bytes > 0 && info.Size() != entry.Bytes {
		return Asset{}, fmt.Errorf("字体 %q 大小不符: 清单 %d，实际 %d", id, entry.Bytes, info.Size())
	}
	f, err := os.Open(path)
	if err != nil {
		return Asset{}, fmt.Errorf("字体 %q 文件缺失: %w", id, err)
	}
	defer f.Close()
	h := sha256.New()
	data, err := io.ReadAll(io.TeeReader(f, h))
	if err != nil {
		return Asset{}, fmt.Errorf("字体 %q 读取失败: %w", id, err)
	}
	gotSHA := hex.EncodeToString(h.Sum(nil))
	if entry.SHA256 != "" && !strings.EqualFold(entry.SHA256, gotSHA) {
		return Asset{}, fmt.Errorf("字体 %q 摘要不符", id)
	}
	subfont := entry.SubFont
	if len(data) >= 4 && string(data[:4]) == "ttcf" {
		data, err = textimg.ExtractTTF(data, subfont)
		if err != nil {
			return Asset{}, fmt.Errorf("字体 %q 子字体提取失败: %w", id, err)
		}
	}
	parsed, err := opentype.Parse(data)
	if err != nil {
		return Asset{}, fmt.Errorf("字体 %q 无法加载: %w", id, err)
	}
	family := entry.Family
	if family == "" {
		family = fontFamily(data)
	}
	if family == "" {
		family = strings.TrimSuffix(file, filepath.Ext(file))
	}
	return Asset{ID: id, File: file, Path: path, SHA256: gotSHA, Family: family, Bold: fontBold(data), SubFont: subfont, Revision: entry.Revision, Font: parsed}, nil
}

// ResolveFamilyFile resolves the one bundled font selected by an ASS family
// name. Manifest aliases are preferred; internal OpenType names are a fallback
// for directories without a manifest. Ambiguous families fail rather than
// silently selecting a different face.
func ResolveFamilyFile(fontsDir, family string) (string, error) {
	family = strings.TrimSpace(family)
	if family == "" {
		return "", errors.New("字幕字体族为空")
	}
	matches := make(map[string]struct{})
	addMatch := func(file string) error {
		if file == "" || filepath.Base(file) != file || file == "." || file == ".." {
			return fmt.Errorf("字体 %q 的资源路径越界", family)
		}
		path := filepath.Join(fontsDir, file)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("字体 %q 文件不可用: %v", family, err)
		}
		matches[path] = struct{}{}
		return nil
	}

	manifestPath := filepath.Join(fontsDir, "manifest.json")
	if _, err := os.Stat(manifestPath); err == nil {
		entries, err := loadManifest(manifestPath)
		if err != nil {
			return "", err
		}
		for id, entry := range entries {
			file := entry.File
			if file == "" {
				file = id
			}
			if equalFontName(family, entry.Family) || equalFontName(family, entry.Name) ||
				equalFontName(family, id) || equalFontName(family, file) {
				if err := addMatch(file); err != nil {
					return "", err
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("检查字体清单失败: %w", err)
	}

	if len(matches) == 0 {
		entries, err := os.ReadDir(fontsDir)
		if err != nil {
			return "", fmt.Errorf("读取字体目录失败: %w", err)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			switch strings.ToLower(filepath.Ext(entry.Name())) {
			case ".ttf", ".otf", ".ttc", ".otc":
			default:
				continue
			}
			path := filepath.Join(fontsDir, entry.Name())
			families := fontFileFamilies(path)
			for _, candidate := range families {
				if equalFontName(family, candidate) {
					if err := addMatch(entry.Name()); err != nil {
						return "", err
					}
					break
				}
			}
		}
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("字体目录中没有所选字体族 %q", family)
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("字体族 %q 对应多个文件，无法确定所选字体", family)
	}
	for path := range matches {
		return path, nil
	}
	panic("unreachable")
}

func equalFontName(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func fontFileFamilies(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	if len(data) >= 12 && string(data[:4]) == "ttcf" {
		count := int(binary.BigEndian.Uint32(data[8:12]))
		if count < 1 || count > 256 {
			return nil
		}
		var families []string
		for i := 0; i < count; i++ {
			faceData, err := textimg.ExtractTTF(data, i)
			if err != nil {
				return nil
			}
			families = append(families, fontFamilies(faceData)...)
		}
		return families
	}
	return fontFamilies(data)
}

func ResolveFaceFile(fontsDir, family string, bold bool) (string, error) {
	entries, err := os.ReadDir(fontsDir)
	if err != nil {
		return "", fmt.Errorf("读取字体目录失败: %w", err)
	}
	matches := make(map[string]struct{})
	parsedAny := false
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".ttf", ".otf", ".ttc", ".otc":
		default:
			continue
		}
		path := filepath.Join(fontsDir, entry.Name())
		faces := fontFileFaces(path)
		if len(faces) > 0 {
			parsedAny = true
		}
		for _, face := range faces {
			if equalFontName(face.family, family) && face.bold == bold {
				matches[path] = struct{}{}
				break
			}
		}
	}
	if len(matches) == 1 {
		for path := range matches {
			return path, nil
		}
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("字体族 %q 的所选字重对应多个文件", family)
	}
	if parsedAny {
		return "", fmt.Errorf("字体目录中没有字体族 %q 的所选字重", family)
	}
	return ResolveFamilyFile(fontsDir, family)
}

type fontFace struct {
	family string
	bold   bool
}

func fontFileFaces(path string) []fontFace {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	if len(data) >= 12 && string(data[:4]) == "ttcf" {
		count := int(binary.BigEndian.Uint32(data[8:12]))
		if count < 1 || count > 256 {
			return nil
		}
		var faces []fontFace
		for i := 0; i < count; i++ {
			faceData, err := textimg.ExtractTTF(data, i)
			if err != nil {
				return nil
			}
			faces = append(faces, fontFaces(faceData)...)
		}
		return faces
	}
	return fontFaces(data)
}

func fontFaces(data []byte) []fontFace {
	families := fontFamilies(data)
	faces := make([]fontFace, 0, len(families))
	for _, family := range families {
		faces = append(faces, fontFace{family: family, bold: fontBold(data)})
	}
	return faces
}

func fontBold(data []byte) bool {
	if len(data) < 12 {
		return false
	}
	numTables := int(binary.BigEndian.Uint16(data[4:6]))
	for i := 0; i < numTables; i++ {
		p := 12 + 16*i
		if p+16 > len(data) || string(data[p:p+4]) != "OS/2" {
			continue
		}
		offset := int(binary.BigEndian.Uint32(data[p+8 : p+12]))
		length := int(binary.BigEndian.Uint32(data[p+12 : p+16]))
		if offset < 0 || length < 6 || offset+length > len(data) {
			return false
		}
		return binary.BigEndian.Uint16(data[offset+4:offset+6]) >= 600
	}
	return false
}

func fontFamilies(data []byte) []string {
	if len(data) < 12 {
		return nil
	}
	numTables := int(binary.BigEndian.Uint16(data[4:6]))
	for i := 0; i < numTables; i++ {
		p := 12 + 16*i
		if p+16 > len(data) || string(data[p:p+4]) != "name" {
			continue
		}
		off := int(binary.BigEndian.Uint32(data[p+8 : p+12]))
		length := int(binary.BigEndian.Uint32(data[p+12 : p+16]))
		if off < 0 || length < 6 || off+length > len(data) {
			return nil
		}
		return parseNameTableFamilies(data[off : off+length])
	}
	return nil
}

func loadManifest(path string) (map[string]manifestEntry, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("字体资源清单路径为空")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取字体资源清单失败: %w", err)
	}
	var doc manifestDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("解析字体资源清单失败: %w", err)
	}
	out := make(map[string]manifestEntry, len(doc.Fonts))
	for _, item := range doc.Fonts {
		if item.ID == "" {
			item.ID = item.File
		}
		if item.ID == "" {
			return nil, errors.New("字体资源清单存在空 ID")
		}
		if _, exists := out[item.ID]; exists {
			return nil, fmt.Errorf("字体资源清单 ID %q 重复", item.ID)
		}
		out[item.ID] = item
	}
	return out, nil
}

func fontFamily(data []byte) string {
	if len(data) < 12 {
		return ""
	}
	numTables := int(binary.BigEndian.Uint16(data[4:6]))
	for i := 0; i < numTables; i++ {
		p := 12 + 16*i
		if p+16 > len(data) || string(data[p:p+4]) != "name" {
			continue
		}
		off := int(binary.BigEndian.Uint32(data[p+8 : p+12]))
		length := int(binary.BigEndian.Uint32(data[p+12 : p+16]))
		if off < 0 || length < 6 || off+length > len(data) {
			return ""
		}
		return parseNameTable(data[off : off+length])
	}
	return ""
}

func parseNameTable(data []byte) string {
	families := parseNameTableFamilies(data)
	if len(families) == 0 {
		return ""
	}
	return families[0]
}

func parseNameTableFamilies(data []byte) []string {
	if len(data) < 6 {
		return nil
	}
	count := int(binary.BigEndian.Uint16(data[2:4]))
	storage := int(binary.BigEndian.Uint16(data[4:6]))
	var preferred []string
	var fallbacks []string
	seen := make(map[string]bool)
	for i := 0; i < count; i++ {
		p := 6 + 12*i
		if p+12 > len(data) {
			return nil
		}
		platform := binary.BigEndian.Uint16(data[p : p+2])
		nameID := binary.BigEndian.Uint16(data[p+6 : p+8])
		if nameID != 16 && nameID != 1 {
			continue
		}
		length := int(binary.BigEndian.Uint16(data[p+8 : p+10]))
		offset := storage + int(binary.BigEndian.Uint16(data[p+10:p+12]))
		if offset < 0 || length < 0 || offset+length > len(data) {
			continue
		}
		raw := data[offset : offset+length]
		var value string
		if platform == 0 || platform == 3 {
			var b strings.Builder
			for j := 0; j+1 < len(raw); j += 2 {
				r := rune(binary.BigEndian.Uint16(raw[j : j+2]))
				if r != 0 {
					b.WriteRune(r)
				}
			}
			value = b.String()
		} else {
			value = string(raw)
		}
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		if nameID == 16 {
			preferred = append(preferred, value)
		} else {
			fallbacks = append(fallbacks, value)
		}
	}
	sort.Strings(fallbacks)
	return append(preferred, fallbacks...)
}

func MissingGlyphs(asset Asset, text string) []rune {
	if asset.Font == nil {
		return []rune{'?'}
	}
	seen := make(map[rune]bool)
	var missing []rune
	for _, r := range text {
		if unicode.IsSpace(r) || r == '\u200b' || seen[r] {
			continue
		}
		seen[r] = true
		index, err := asset.Font.GlyphIndex(nil, r)
		if err != nil || index == 0 {
			missing = append(missing, r)
		}
	}
	return missing
}

func RequireGlyphs(asset Asset, cues []string) error {
	seen := make(map[rune]bool)
	var missing []rune
	for _, text := range cues {
		for _, r := range MissingGlyphs(asset, text) {
			if !seen[r] {
				seen[r] = true
				missing = append(missing, r)
			}
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("字体 %q 缺少字形: %s", asset.ID, string(missing))
	}
	return nil
}

type Style struct {
	FontID       string
	FontSize     int
	MaxLines     int
	BottomMargin int
	Outline      int
	Shadow       int
}

func DefaultStyle() Style {
	return Style{FontID: "SourceHanSansCN-Regular.otf", FontSize: 54, MaxLines: 2, BottomMargin: 48, Outline: 2, Shadow: 1}
}

func (s Style) Validate() error {
	if strings.TrimSpace(s.FontID) == "" || filepath.Base(s.FontID) != s.FontID {
		return fmt.Errorf("非法字体 ID %q", s.FontID)
	}
	if s.FontSize != 0 && (s.FontSize < 12 || s.FontSize > 300) {
		return fmt.Errorf("字幕字号 %d 越界", s.FontSize)
	}
	if s.MaxLines < 1 || s.MaxLines > 2 {
		return fmt.Errorf("字幕最大行数 %d 越界", s.MaxLines)
	}
	if s.BottomMargin < 0 || s.BottomMargin > 2000 || s.Outline < 0 || s.Outline > 20 || s.Shadow < 0 || s.Shadow > 20 {
		return errors.New("字幕边距或描边参数越界")
	}
	return nil
}

type Layout struct {
	Lines       []string
	Width       int
	LineHeight  int
	Bottom      int
	BaselineGap int
}

func LayoutText(face font.Face, text string, width, maxLines int) (Layout, error) {
	if face == nil {
		return Layout{}, errors.New("字幕排版字体为空")
	}
	if width <= 0 || maxLines <= 0 {
		return Layout{}, errors.New("字幕排版尺寸无效")
	}
	var lines []string
	for _, paragraph := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		lines = append(lines, wrapLine(face, paragraph, width)...)
	}
	if len(lines) == 0 {
		lines = []string{""}
	}
	if len(lines) > maxLines {
		return Layout{}, fmt.Errorf("字幕需 %d 行，超过上限 %d", len(lines), maxLines)
	}
	metrics := face.Metrics()
	lineHeight := (metrics.Height + fixed.I(1)/2).Ceil()
	if lineHeight <= 0 {
		lineHeight = (metrics.Ascent + metrics.Descent).Ceil()
	}
	layout := Layout{Lines: lines, LineHeight: lineHeight, BaselineGap: metrics.Descent.Ceil()}
	for _, line := range lines {
		bounds, _ := font.BoundString(face, line)
		lineWidth := (bounds.Max.X - bounds.Min.X).Ceil()
		if lineWidth > layout.Width {
			layout.Width = lineWidth
		}
	}
	if layout.Width > width {
		return Layout{}, fmt.Errorf("字幕宽度 %d 超过可用宽度 %d", layout.Width, width)
	}
	return layout, nil
}

func wrapLine(face font.Face, text string, width int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return []string{""}
	}
	units := splitUnits(text)
	var lines []string
	current := ""
	for _, unit := range units {
		candidate := current + unit
		if measure(face, candidate) <= width || current == "" {
			current = candidate
			continue
		}
		lines = append(lines, strings.TrimSpace(current))
		current = strings.TrimLeftFunc(unit, unicode.IsSpace)
	}
	if current != "" {
		lines = append(lines, strings.TrimSpace(current))
	}
	return lines
}

func splitUnits(text string) []string {
	var units []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			units = append(units, word.String())
			word.Reset()
		}
	}
	for _, r := range text {
		if r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_'%-.", r)) {
			word.WriteRune(r)
			continue
		}
		flush()
		units = append(units, string(r))
	}
	flush()
	return units
}

func measure(face font.Face, text string) int {
	bounds, _ := font.BoundString(face, text)
	return (bounds.Max.X - bounds.Min.X).Ceil()
}

type Info struct {
	ID     string `json:"id"`
	Family string `json:"family"`
	File   string `json:"file"`
}

func List(sourceManifestPath string) ([]Info, error) {
	entries, err := loadManifest(sourceManifestPath)
	if err != nil {
		return nil, err
	}
	out := make([]Info, 0, len(entries))
	for id, entry := range entries {
		family := entry.Family
		if family == "" {
			family = entry.Name
		}
		if family == "" {
			family = strings.TrimSuffix(entry.File, filepath.Ext(entry.File))
		}
		out = append(out, Info{ID: id, Family: family, File: entry.File})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

type ReservedArea struct {
	Top    int
	Bottom int
}

func (s Style) EffectiveSize(width, height int) int {
	if s.FontSize > 0 {
		return s.FontSize
	}
	size := height * 9 / 200
	if size < 24 {
		size = 24
	}
	if max := width / 18; size > max {
		size = max
	}
	if size > 96 {
		size = 96
	}
	if size < 12 {
		size = 12
	}
	return size
}

func LayoutSubtitle(asset Asset, text string, width, height int, style Style, reserved []ReservedArea) (Layout, error) {
	if width <= 0 || height <= 0 {
		return Layout{}, errors.New("字幕画布尺寸无效")
	}
	if style.FontSize == 0 {
		style.FontSize = style.EffectiveSize(width, height)
	}
	if err := style.Validate(); err != nil {
		return Layout{}, err
	}
	horizontalMargin := width / 20
	if horizontalMargin < 24 {
		horizontalMargin = 24
	}
	bottomMargin := style.BottomMargin
	for _, area := range reserved {
		if area.Top < 0 || area.Bottom > height || area.Top >= area.Bottom {
			return Layout{}, errors.New("字幕保留区无效")
		}
		if area.Bottom > height-bottomMargin && area.Top < height {
			bottomMargin = height - area.Top + 8
		}
	}
	if bottomMargin >= height-12 {
		return Layout{}, errors.New("字幕保留区占满画布")
	}
	face, err := opentype.NewFace(asset.Font, &opentype.FaceOptions{Size: float64(style.FontSize), DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return Layout{}, err
	}
	defer face.Close()
	layout, err := LayoutText(face, text, width-2*horizontalMargin, style.MaxLines)
	if err != nil {
		return Layout{}, err
	}
	layout.Bottom = height - bottomMargin
	totalHeight := layout.LineHeight * len(layout.Lines)
	if layout.Bottom-totalHeight < 12 {
		return Layout{}, errors.New("字幕布局超出安全画布")
	}
	return layout, nil
}
