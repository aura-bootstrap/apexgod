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

// 13.6:AHash==0(纯色/黑帧)与连续同哈希(静帧)位置不参与最长匹配评分(R2.B.19)。
// 黑场相接时未掩码版把错位黑帧当真重叠虚报 k;掩码版归零。真重叠不受掩码影响。
func TestAlignMaskedLowInfo(t *testing.T) {
	// 掩码规则:首帧 0 掩、连续同哈希掩、孤立非零不掩
	m := LowInfoMask([]uint64{0, 5, 5, 7, 0})
	want := []bool{true, false, true, false, true}
	for i := range want {
		if m[i] != want[i] {
			t.Fatalf("LowInfoMask[%d]=%v want %v", i, m[i], want[i])
		}
	}

	// 黑场相接:尾 5 黑帧 vs 头 3 黑帧,无真实内容重叠。
	// 未掩码:错位黑帧汉明 0 全过阈 → 虚报 k=3;掩码:黑帧位置全剔除 → 0。
	tail := []uint64{111, 0, 0, 0, 0, 0}
	head := []uint64{0, 0, 0, 222, 333, 444}
	if k := Align(tail, head, 5); k != 3 {
		t.Fatalf("unmasked should inflate to 3, got %d", k)
	}
	if k := AlignMasked(tail, head, LowInfoMask(tail), LowInfoMask(head), 5); k != 0 {
		t.Fatalf("masked must return 0, got %d", k)
	}

	// 静帧(连续同哈希)同样剔除,但真重叠 k=3 保留
	t2 := []uint64{50, 50, 50, 7, 8, 9}
	h2 := []uint64{7, 8, 9, 50, 50, 50}
	if k := AlignMasked(t2, h2, LowInfoMask(t2), LowInfoMask(h2), 5); k != 3 {
		t.Fatalf("genuine overlap must survive masking, got %d", k)
	}

	// 无低信息量帧时与 Align 逐字一致
	a := []uint64{10, 20, 30, 40, 50, 60}
	b := []uint64{30, 40, 50, 99}
	if got, want2 := AlignMasked(a, b, LowInfoMask(a), LowInfoMask(b), 5), Align(a, b, 5); got != want2 {
		t.Fatalf("no low-info frames: masked %d != unmasked %d", got, want2)
	}
}
