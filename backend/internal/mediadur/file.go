package mediadur

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
)

// maxFileSize 切片产物预期远小于此;整文件读入内存的防御上限。
const maxFileSize = 4 << 30 // 4GiB

// ChooseSeconds 在 [min,max] 内均匀随机取一个整数秒(对应 choose_target_seconds);
// min==max 时返回定值。min<=0 或 max<min 报错。
func ChooseSeconds(minimum, maximum int64) (int64, error) {
	if minimum <= 0 {
		return 0, fmt.Errorf("时长区间下限必须是大于零的整数秒数")
	}
	if maximum < minimum {
		return 0, fmt.Errorf("最大时长不能小于最小时长")
	}
	if maximum == minimum {
		return minimum, nil
	}
	n, err := rand.Int(rand.Reader, big.NewInt(maximum-minimum+1))
	if err != nil {
		return 0, fmt.Errorf("随机时长生成失败: %w", err)
	}
	return minimum + n.Int64(), nil
}

// PatchFile 安全改写 path 的容器声明时长:
// 读全文件 → 内存改写 → 写同目录临时文件并 fsync → 重新解析校验 → 原子替换原文件。
// 任一步失败都不动原文件,临时文件尽力清理。返回改写记录(供日志)。
func PatchFile(path string, targetSeconds int64) ([]DurationChange, error) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".mp4" && ext != ".mov" {
		return nil, fmt.Errorf("只支持 MP4 和 MOV 文件: %s", path)
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("源文件不存在: %s", path)
	}
	if st.Size() == 0 {
		return nil, fmt.Errorf("媒体文件为空: %s", path)
	}
	if st.Size() > maxFileSize {
		return nil, fmt.Errorf("文件超过 4GiB 防御上限: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	changes, err := PatchDurationInPlace(data, targetSeconds)
	if err != nil {
		return nil, err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".mediadur-*.tmp")
	if err != nil {
		return nil, err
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
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}

	// 回读临时文件校验(而非信内存),与 Python 版 verify 语义一致
	written, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, err
	}
	if err := VerifyDuration(written, targetSeconds, changes); err != nil {
		return nil, err
	}
	if err := replaceFile(tmpPath, path); err != nil {
		return nil, fmt.Errorf("原子替换失败: %w", err)
	}
	cleanup = false
	return changes, nil
}
