// Package mediadur 严格解析 MP4/MOV box 结构并改写容器声明时长
// (mvhd/tkhd/mdhd 的 duration 字段,并同步 elst 内容条目段时长使
// 编辑列表总时长跟随 tkhd;采样表与媒体内容不动)。
// 移植自窜天猴媒体时长工具 media_boxes.py,语义逐条对齐:
// 只认 moov→mvhd、trak→tkhd、trak→mdia→mdhd 合法层级路径,
// 同名 box 出现在其它层级一律拒绝(防止用无关 timescale 误改)。
// elst 为移植版扩展:ffmpeg 产物带编辑列表,只改三头 ffprobe 仍显示真实时长。
package mediadur

import (
	"encoding/binary"
	"fmt"
)

// containerBoxes 可下钻的容器 box。
var containerBoxes = map[string]bool{
	"edts": true, "mdia": true, "minf": true,
	"moov": true, "stbl": true, "trak": true,
}

// Box 一个 MP4/MOV box 的区间描述([Start,End),含头)。
type Box struct {
	Kind       string
	Start, End int
	HeaderSize int
}

func readUint(data []byte, offset, size int) (uint64, error) {
	end := offset + size
	if offset < 0 || end > len(data) {
		return 0, fmt.Errorf("媒体字段超出文件范围")
	}
	var v uint64
	for _, b := range data[offset:end] {
		v = v<<8 | uint64(b)
	}
	return v, nil
}

// IterBoxes 枚举 [start,end) 内的直接子 box(严格边界校验)。
func IterBoxes(data []byte, start, end int) ([]Box, error) {
	if start < 0 || end < start || end > len(data) {
		return nil, fmt.Errorf("媒体容器边界无效")
	}
	var out []Box
	pos := start
	for pos < end {
		remaining := end - pos
		if remaining < 8 {
			return nil, fmt.Errorf("媒体 box 头不完整")
		}
		size32 := binary.BigEndian.Uint32(data[pos : pos+4])
		kind := string(data[pos+4 : pos+8])
		headerSize := 8
		var boxSize uint64
		switch size32 {
		case 1:
			if remaining < 16 {
				return nil, fmt.Errorf("媒体 extended-size box 头不完整")
			}
			boxSize = binary.BigEndian.Uint64(data[pos+8 : pos+16])
			headerSize = 16
		case 0:
			boxSize = uint64(end - pos)
		default:
			boxSize = uint64(size32)
		}
		if boxSize < uint64(headerSize) {
			return nil, fmt.Errorf("%q box 的长度小于头部长度", kind)
		}
		boxEnd := pos + int(boxSize)
		if boxEnd > end {
			return nil, fmt.Errorf("%q box 超出父容器边界", kind)
		}
		if boxEnd <= pos {
			return nil, fmt.Errorf("%q box 长度无效", kind)
		}
		out = append(out, Box{Kind: kind, Start: pos, End: boxEnd, HeaderSize: headerSize})
		pos = boxEnd
	}
	return out, nil
}

// WalkBoxes 深度优先遍历(含容器下钻)。
func WalkBoxes(data []byte, start, end int) ([]Box, error) {
	var out []Box
	items, err := IterBoxes(data, start, end)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		out = append(out, item)
		if containerBoxes[item.Kind] {
			children, err := WalkBoxes(data, item.Start+item.HeaderSize, item.End)
			if err != nil {
				return nil, err
			}
			out = append(out, children...)
		}
	}
	return out, nil
}

// DurationField 一个时长字段的位置与刻度。
type DurationField struct {
	Kind   string // mvhd | tkhd | mdhd
	Offset int    // duration 值的字节偏移
	Size   int    // 4 或 8 字节
	Scale  uint64 // timescale(tkhd 用电影 timescale)
	Value  uint64 // 原始值(单位 1/Scale 秒)
}

// Seconds 当前声明秒数。
func (f DurationField) Seconds() float64 { return float64(f.Value) / float64(f.Scale) }

// DurationChange 一次改写记录。
type DurationChange struct {
	Kind         string
	Offset, Size int
	Scale        uint64
	OldValue     uint64
	NewValue     uint64
}

// movieOrMediaField 解析 mvhd/mdhd(version 0/1)。
func movieOrMediaField(data []byte, item Box) (DurationField, error) {
	payload := item.Start + item.HeaderSize
	if payload+4 > item.End {
		return DurationField{}, fmt.Errorf("%s box 内容不完整", item.Kind)
	}
	var timescaleOffset, durationOffset, durationSize int
	switch data[payload] {
	case 0:
		timescaleOffset, durationOffset, durationSize = payload+12, payload+16, 4
	case 1:
		timescaleOffset, durationOffset, durationSize = payload+20, payload+24, 8
	default:
		return DurationField{}, fmt.Errorf("不支持的 %s 版本: %d", item.Kind, data[payload])
	}
	if durationOffset+durationSize > item.End {
		return DurationField{}, fmt.Errorf("%s 时长字段不完整", item.Kind)
	}
	scale, err := readUint(data, timescaleOffset, 4)
	if err != nil {
		return DurationField{}, err
	}
	if scale == 0 {
		return DurationField{}, fmt.Errorf("%s timescale 无效", item.Kind)
	}
	value, err := readUint(data, durationOffset, durationSize)
	if err != nil {
		return DurationField{}, err
	}
	return DurationField{item.Kind, durationOffset, durationSize, scale, value}, nil
}

// trackField 解析 tkhd(duration 以电影 timescale 计)。
func trackField(data []byte, item Box, movieScale uint64) (DurationField, error) {
	payload := item.Start + item.HeaderSize
	if payload+4 > item.End {
		return DurationField{}, fmt.Errorf("tkhd box 内容不完整")
	}
	var durationOffset, durationSize int
	switch data[payload] {
	case 0:
		durationOffset, durationSize = payload+20, 4
	case 1:
		durationOffset, durationSize = payload+28, 8
	default:
		return DurationField{}, fmt.Errorf("不支持的 tkhd 版本: %d", data[payload])
	}
	if durationOffset+durationSize > item.End {
		return DurationField{}, fmt.Errorf("tkhd 时长字段不完整")
	}
	value, err := readUint(data, durationOffset, durationSize)
	if err != nil {
		return DurationField{}, err
	}
	return DurationField{"tkhd", durationOffset, durationSize, movieScale, value}, nil
}

// editEntry elst 的一个条目(segment_duration 以电影 timescale 计)。
type editEntry struct {
	Offset    int   // segment_duration 字节偏移
	Size      int   // 4 或 8 字节
	MediaTime int64 // -1=空编辑(前置间隙,保持不动)
	SegDur    uint64
}

// elstEntries 解析 trak→edts→elst 的条目(至多一个 edts、一个 elst,否则拒绝)。
// 无编辑列表返回 (nil,-1,nil);条目数必须与 box 长度严格吻合。
func elstEntries(data []byte, track Box) ([]editEntry, int, error) {
	trackChildren, err := IterBoxes(data, track.Start+track.HeaderSize, track.End)
	if err != nil {
		return nil, -1, err
	}
	var editsBoxes []Box
	for _, item := range trackChildren {
		if item.Kind == "edts" {
			editsBoxes = append(editsBoxes, item)
		}
	}
	if len(editsBoxes) > 1 {
		return nil, -1, fmt.Errorf("trak 包含多个直接子级 edts box")
	}
	if len(editsBoxes) == 0 {
		return nil, -1, nil
	}
	editsChildren, err := IterBoxes(data, editsBoxes[0].Start+editsBoxes[0].HeaderSize, editsBoxes[0].End)
	if err != nil {
		return nil, -1, err
	}
	var elsts []Box
	for _, item := range editsChildren {
		if item.Kind == "elst" {
			elsts = append(elsts, item)
		}
	}
	if len(elsts) > 1 {
		return nil, -1, fmt.Errorf("edts 包含多个直接子级 elst box")
	}
	if len(elsts) == 0 {
		return nil, -1, nil
	}
	elst := elsts[0]
	payload := elst.Start + elst.HeaderSize
	if payload+8 > elst.End {
		return nil, -1, fmt.Errorf("elst box 内容不完整")
	}
	var entrySize int
	switch data[payload] {
	case 0:
		entrySize = 12
	case 1:
		entrySize = 20
	default:
		return nil, -1, fmt.Errorf("不支持的 elst 版本: %d", data[payload])
	}
	count, err := readUint(data, payload+4, 4)
	if err != nil {
		return nil, -1, err
	}
	if payload+8+int(count)*entrySize != elst.End {
		return nil, -1, fmt.Errorf("elst 条目数与 box 长度不一致")
	}
	entries := make([]editEntry, 0, count)
	pos := payload + 8
	for i := uint64(0); i < count; i++ {
		size := 4
		if entrySize == 20 {
			size = 8
		}
		segDur, err := readUint(data, pos, size)
		if err != nil {
			return nil, -1, err
		}
		mt, err := readUint(data, pos+size, size)
		if err != nil {
			return nil, -1, err
		}
		mediaTime := int64(mt)
		if size == 4 {
			mediaTime = int64(int32(mt))
		}
		if mediaTime < -1 {
			return nil, -1, fmt.Errorf("elst media_time 非法: %d", mediaTime)
		}
		entries = append(entries, editEntry{Offset: pos, Size: size, MediaTime: mediaTime, SegDur: segDur})
		pos += entrySize
	}
	return entries, elst.Start, nil
}

// FindDurationFields 只在合法 ISO BMFF 层级路径上定位时长字段。
func FindDurationFields(data []byte) ([]DurationField, error) {
	fields, _, err := parseAll(data)
	return fields, err
}

// parseAll 定位全部时长字段,并按 trak 分组解析编辑列表(供同步改写)。
func parseAll(data []byte) ([]DurationField, [][]editEntry, error) {
	top, err := IterBoxes(data, 0, len(data))
	if err != nil {
		return nil, nil, err
	}
	var movies []Box
	for _, item := range top {
		if item.Kind == "moov" {
			movies = append(movies, item)
		}
	}
	if len(movies) > 1 {
		return nil, nil, fmt.Errorf("文件包含多个 moov box,无法确定唯一电影时长")
	}

	var fields []DurationField
	var edits [][]editEntry
	accepted := map[int]bool{}
	if len(movies) == 1 {
		movie := movies[0]
		movieChildren, err := IterBoxes(data, movie.Start+movie.HeaderSize, movie.End)
		if err != nil {
			return nil, nil, err
		}
		var movieHeaders []Box
		for _, item := range movieChildren {
			if item.Kind == "mvhd" {
				movieHeaders = append(movieHeaders, item)
			}
		}
		if len(movieHeaders) != 1 {
			return nil, nil, fmt.Errorf("moov 必须包含且只能包含一个直接子级 mvhd box")
		}
		movieField, err := movieOrMediaField(data, movieHeaders[0])
		if err != nil {
			return nil, nil, err
		}
		fields = append(fields, movieField)
		accepted[movieHeaders[0].Start] = true

		for _, track := range movieChildren {
			if track.Kind != "trak" {
				continue
			}
			trackChildren, err := IterBoxes(data, track.Start+track.HeaderSize, track.End)
			if err != nil {
				return nil, nil, err
			}
			var trackHeaders []Box
			for _, item := range trackChildren {
				if item.Kind == "tkhd" {
					trackHeaders = append(trackHeaders, item)
				}
			}
			if len(trackHeaders) > 1 {
				return nil, nil, fmt.Errorf("trak 包含多个直接子级 tkhd box")
			}
			if len(trackHeaders) == 1 {
				f, err := trackField(data, trackHeaders[0], movieField.Scale)
				if err != nil {
					return nil, nil, err
				}
				fields = append(fields, f)
				accepted[trackHeaders[0].Start] = true
			}

			entries, elstStart, err := elstEntries(data, track)
			if err != nil {
				return nil, nil, err
			}
			if elstStart >= 0 {
				accepted[elstStart] = true
			}
			if len(entries) > 0 {
				edits = append(edits, entries)
			}

			var mediaBoxes []Box
			for _, item := range trackChildren {
				if item.Kind == "mdia" {
					mediaBoxes = append(mediaBoxes, item)
				}
			}
			if len(mediaBoxes) > 1 {
				return nil, nil, fmt.Errorf("trak 包含多个直接子级 mdia box")
			}
			if len(mediaBoxes) == 1 {
				mediaChildren, err := IterBoxes(data, mediaBoxes[0].Start+mediaBoxes[0].HeaderSize, mediaBoxes[0].End)
				if err != nil {
					return nil, nil, err
				}
				var mediaHeaders []Box
				for _, item := range mediaChildren {
					if item.Kind == "mdhd" {
						mediaHeaders = append(mediaHeaders, item)
					}
				}
				if len(mediaHeaders) > 1 {
					return nil, nil, fmt.Errorf("mdia 包含多个直接子级 mdhd box")
				}
				if len(mediaHeaders) == 1 {
					f, err := movieOrMediaField(data, mediaHeaders[0])
					if err != nil {
						return nil, nil, err
					}
					fields = append(fields, f)
					accepted[mediaHeaders[0].Start] = true
				}
			}
		}
	}

	// 同名 box 出现在其它层级 = 歧义,拒绝修改(防用错 timescale)。
	all, err := WalkBoxes(data, 0, len(data))
	if err != nil {
		return nil, nil, err
	}
	for _, item := range all {
		if (item.Kind == "mvhd" || item.Kind == "tkhd" || item.Kind == "mdhd" || item.Kind == "elst") && !accepted[item.Start] {
			return nil, nil, fmt.Errorf("%s box 位于不支持的容器层级", item.Kind)
		}
	}
	return fields, edits, nil
}

// PatchDurationInPlace 把全部时长字段改写为 targetSeconds(先全量校验再统一写,
// 失败不留半成品)。elst 同步:内容条目=目标-前置间隙,使轨道编辑列表总时长
// 等于 tkhd,ffprobe/平台按编辑列表口径也能读到伪装时长。返回改写记录。
func PatchDurationInPlace(data []byte, targetSeconds int64) ([]DurationChange, error) {
	if targetSeconds <= 0 {
		return nil, fmt.Errorf("目标时长必须是大于零的整数秒数")
	}
	fields, edits, err := parseAll(data)
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("没有找到可修改的 mvhd、tkhd 或 mdhd 时长字段")
	}
	changes := make([]DurationChange, 0, len(fields))
	for _, f := range fields {
		target := uint64(targetSeconds) * f.Scale
		maximum := uint64(1)<<(f.Size*8) - 1
		if target > maximum {
			return nil, fmt.Errorf("目标时长无法写入 %s 的 %d 位字段", f.Kind, f.Size*8)
		}
		changes = append(changes, DurationChange{
			Kind: f.Kind, Offset: f.Offset, Size: f.Size, Scale: f.Scale,
			OldValue: f.Value, NewValue: target,
		})
	}
	movieScale := fields[0].Scale // fields[0] 恒为 mvhd
	for _, entries := range edits {
		var gaps uint64
		content := -1
		for i, e := range entries {
			if e.MediaTime < 0 {
				gaps += e.SegDur
				continue
			}
			if content >= 0 {
				return nil, fmt.Errorf("elst 包含多段内容条目,不支持同步改写")
			}
			content = i
		}
		if content < 0 {
			return nil, fmt.Errorf("elst 没有内容条目,无法同步时长")
		}
		total := uint64(targetSeconds) * movieScale
		if total <= gaps {
			return nil, fmt.Errorf("目标时长无法容纳 elst 前置间隙")
		}
		e := entries[content]
		newValue := total - gaps
		if maximum := uint64(1)<<(e.Size*8) - 1; newValue > maximum {
			return nil, fmt.Errorf("目标时长无法写入 elst 的 %d 位字段", e.Size*8)
		}
		changes = append(changes, DurationChange{
			Kind: "elst", Offset: e.Offset, Size: e.Size, Scale: movieScale,
			OldValue: e.SegDur, NewValue: newValue,
		})
	}
	for _, ch := range changes {
		v := ch.NewValue
		for i := ch.Size - 1; i >= 0; i-- {
			data[ch.Offset+i] = byte(v)
			v >>= 8
		}
	}
	return changes, nil
}

// VerifyDuration 重新解析,校验全部字段都已写成目标值(elst 按其改写值)。
func VerifyDuration(data []byte, targetSeconds int64, expected []DurationChange) error {
	fields, edits, err := parseAll(data)
	if err != nil {
		return err
	}
	type key struct {
		kind   string
		offset int
		size   int
	}
	actual := map[key]DurationField{}
	for _, f := range fields {
		actual[key{f.Kind, f.Offset, f.Size}] = f
	}
	for _, entries := range edits {
		for _, e := range entries {
			actual[key{"elst", e.Offset, e.Size}] = DurationField{
				Kind: "elst", Offset: e.Offset, Size: e.Size,
				Scale: fields[0].Scale, Value: e.SegDur,
			}
		}
	}
	for _, ch := range expected {
		f, ok := actual[key{ch.Kind, ch.Offset, ch.Size}]
		if !ok || f.Scale != ch.Scale || f.Value != ch.NewValue {
			return fmt.Errorf("写入后的 %s 时长校验失败", ch.Kind)
		}
		if ch.Kind != "elst" && f.Value != uint64(targetSeconds)*f.Scale {
			return fmt.Errorf("写入后的 %s 时长校验失败", ch.Kind)
		}
	}
	return nil
}
