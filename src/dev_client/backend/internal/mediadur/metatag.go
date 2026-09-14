package mediadur

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ffmpeg 的 mov muxer 总是强制写入自身 Lavf 版本串,-metadata encoder= 会被覆盖,
// 只能在出产后二进制替换 ©too 标签。等长就地改写(截断/空格补齐),
// 不动任何 box 长度与偏移,零结构风险。

// findChild 在 [start,end) 的直接子 box 中找首个指定类型。
func findChild(data []byte, start, end int, kind string) (Box, error) {
	items, err := IterBoxes(data, start, end)
	if err != nil {
		return Box{}, err
	}
	for _, item := range items {
		if item.Kind == kind {
			return item, nil
		}
	}
	return Box{}, fmt.Errorf("缺少 %q box", kind)
}

// encoderTagSpan 定位 ©too 文本区间 [start,end):moov/udta/meta(FullBox 跳 4 字节)/ilst/©too/data(跳类型与 locale 各 4 字节)。
func encoderTagSpan(data []byte) (int, int, error) {
	moov, err := findChild(data, 0, len(data), "moov")
	if err != nil {
		return 0, 0, err
	}
	udta, err := findChild(data, moov.Start+moov.HeaderSize, moov.End, "udta")
	if err != nil {
		return 0, 0, err
	}
	meta, err := findChild(data, udta.Start+udta.HeaderSize, udta.End, "meta")
	if err != nil {
		return 0, 0, err
	}
	ilst, err := findChild(data, meta.Start+meta.HeaderSize+4, meta.End, "ilst")
	if err != nil {
		return 0, 0, err
	}
	too, err := findChild(data, ilst.Start+ilst.HeaderSize, ilst.End, "\xa9too")
	if err != nil {
		return 0, 0, err
	}
	dbox, err := findChild(data, too.Start+too.HeaderSize, too.End, "data")
	if err != nil {
		return 0, 0, err
	}
	start := dbox.Start + dbox.HeaderSize + 8
	if start > dbox.End {
		return 0, 0, fmt.Errorf("©too data box 过短")
	}
	return start, dbox.End, nil
}

// fitTag 把目标串等长适配到区间长度:超长截断,不足补空格。
func fitTag(encoder string, length int) []byte {
	b := []byte(encoder)
	if len(b) > length {
		b = b[:length]
	}
	out := make([]byte, length)
	copy(out, b)
	for i := len(b); i < length; i++ {
		out[i] = ' '
	}
	return out
}

// PatchEncoderInPlace 等长替换 encoder 文本。现值必须是 Lavf 前缀(ffmpeg 默认串),
// 否则说明产物结构非预期,拒绝改写。
func PatchEncoderInPlace(data []byte, encoder string) error {
	if encoder == "" || strings.ContainsAny(encoder, "\x00\r\n") {
		return fmt.Errorf("encoder 串非法")
	}
	start, end, err := encoderTagSpan(data)
	if err != nil {
		return err
	}
	if cur := string(data[start:end]); !strings.HasPrefix(cur, "Lavf") {
		return fmt.Errorf("encoder 标签不是 ffmpeg 默认串(%q),拒绝覆盖", cur)
	}
	copy(data[start:end], fitTag(encoder, end-start))
	return nil
}

// VerifyEncoder 回读校验 encoder 文本已按等长口径替换为目标串。
func VerifyEncoder(data []byte, encoder string) error {
	start, end, err := encoderTagSpan(data)
	if err != nil {
		return err
	}
	if !bytes.Equal(data[start:end], fitTag(encoder, end-start)) {
		return fmt.Errorf("encoder 标签校验失败: %q", string(data[start:end]))
	}
	return nil
}

// PatchEncoder 安全改写 path 的 ©too(encoder)标签,安全语义与 PatchFile 相同:
// 读全文件 → 内存改写 → 写同目录临时文件并 fsync → 回读校验 → 原子替换,失败不动原文件。
func PatchEncoder(path, encoder string) error {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".mp4" && ext != ".mov" {
		return fmt.Errorf("只支持 MP4 和 MOV 文件: %s", path)
	}
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("源文件不存在: %s", path)
	}
	if st.Size() == 0 {
		return fmt.Errorf("媒体文件为空: %s", path)
	}
	if st.Size() > maxFileSize {
		return fmt.Errorf("文件超过 4GiB 防御上限: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := PatchEncoderInPlace(data, encoder); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".metaenc-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	written, err := os.ReadFile(tmpPath)
	if err != nil {
		return err
	}
	if err := VerifyEncoder(written, encoder); err != nil {
		return err
	}
	if err := replaceFile(tmpPath, path); err != nil {
		return fmt.Errorf("原子替换失败: %w", err)
	}
	cleanup = false
	return nil
}
