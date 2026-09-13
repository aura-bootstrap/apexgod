package fingerprint

import "testing"

func TestAHash(t *testing.T) {
	// 全同值帧：均≥均值 → 全 1
	same := make([]byte, 64)
	for i := range same {
		same[i] = 100
	}
	if h := AHash(same); h != ^uint64(0) {
		t.Fatalf("uniform frame hash = %x", h)
	}
	// 一半亮一半暗
	var half [64]byte
	for i := 0; i < 32; i++ {
		half[i] = 255
	}
	h := AHash(half[:])
	// 前 32 位为 1
	if h>>32 != 0xFFFFFFFF || h<<32 != 0 {
		t.Fatalf("half frame hash = %x", h)
	}
	// 100 像素(hash_size=10)截断回归:像素 50 的回绕落点无碰撞,
	// 其明暗变化必须体现在哈希里(旧实现前 36 像素被移出丢失)
	full := make([]byte, 100)
	for i := range full {
		full[i] = 100
	}
	dark := make([]byte, 100)
	copy(dark, full)
	dark[50] = 0
	if AHash(full) == AHash(dark) {
		t.Fatal("100-pixel hash ignores pixel 50 (fold broken)")
	}
}

func TestPHash(t *testing.T) {
	if PHash(nil) != 0 || PHash(make([]byte, 1000)) != 0 {
		t.Fatal("invalid grayscale frame should hash to zero")
	}
	horizontal := make([]byte, 32*32)
	bright := make([]byte, 32*32)
	vertical := make([]byte, 32*32)
	large := make([]byte, 64*64)
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			v := byte(40)
			if y >= 16 {
				v = 180
			}
			horizontal[y*32+x] = v
			bright[y*32+x] = v + 20
			if x >= 16 {
				vertical[y*32+x] = 180
			} else {
				vertical[y*32+x] = 40
			}
		}
	}
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			large[y*64+x] = horizontal[(y/2)*32+x/2]
		}
	}
	base := PHash(horizontal)
	if base == 0 {
		t.Fatal("structured frame should produce non-zero hash")
	}
	if got := PHash(horizontal); got != base {
		t.Fatalf("same frame hash changed: %x != %x", got, base)
	}
	if got := PHash(bright); got != base {
		t.Fatalf("brightness shift changed hash: %x != %x", got, base)
	}
	if got := PHash(large); got != base {
		t.Fatalf("proportional resize changed hash: %x != %x", got, base)
	}
	if got := PHash(vertical); got == base {
		t.Fatalf("different structure produced same hash: %x", got)
	}
}

func TestHamming(t *testing.T) {
	if Hamming(0, 0) != 0 {
		t.Fatal("same hash distance should be 0")
	}
	if Hamming(0, ^uint64(0)) != 64 {
		t.Fatal("opposite hashes distance should be 64")
	}
}

func TestAlign(t *testing.T) {
	// tail 末尾 4 帧 == head 开头 4 帧
	tail := []uint64{1, 2, 10, 11, 12, 13}
	head := []uint64{10, 11, 12, 13, 99, 98}
	if k := Align(tail, head, 0); k != 4 {
		t.Fatalf("k = %d, want 4", k)
	}
	// 无重叠
	if k := Align([]uint64{1, 2, 3}, []uint64{9, 9, 9}, 0); k != 0 {
		t.Fatalf("k = %d, want 0", k)
	}
	// 全等
	if k := Align([]uint64{5, 5, 5}, []uint64{5, 5, 5}, 0); k != 3 {
		t.Fatalf("k = %d, want 3", k)
	}
	// 容忍阈值：差 1 位可接受
	tail2 := []uint64{100, 0b1010}
	head2 := []uint64{0b1011, 777} // 与 0b1010 差 1 位
	if k := Align(tail2, head2, 1); k != 1 {
		t.Fatalf("tolerant k = %d, want 1", k)
	}
	if k := Align(tail2, head2, 0); k != 0 {
		t.Fatalf("strict k = %d, want 0", k)
	}
	// 部分错位：只有末尾 2 帧对上
	tail3 := []uint64{50, 60, 70, 80}
	head3 := []uint64{70, 80, 90}
	if k := Align(tail3, head3, 0); k != 2 {
		t.Fatalf("k = %d, want 2", k)
	}
	// 长度不等
	if k := Align([]uint64{1, 2, 3, 4, 5}, []uint64{4, 5}, 0); k != 2 {
		t.Fatalf("k = %d, want 2", k)
	}
	// 周期性内容：尾部整体周期 2，头也周期 2，对齐应取完整可匹配长度
	periodTail := []uint64{7, 8, 7, 8, 7, 8}
	periodHead := []uint64{7, 8, 7, 8, 9, 9}
	if k := Align(periodTail, periodHead, 0); k != 4 {
		t.Fatalf("periodic k = %d, want 4", k)
	}
	// 低信息量回归:错位帧汉明 8 也在阈值 10 内,贪心最长会过延伸到 6;
	// 真重叠 4 帧距离 0,评分制应锁定 4
	lowTail := []uint64{0xFF, 0xFF, 0, 0, 0, 0}
	lowHead := []uint64{0, 0, 0, 0, 0xFF, 0xFF}
	if k := Align(lowTail, lowHead, 10); k != 4 {
		t.Fatalf("low-entropy k = %d, want 4", k)
	}
}
