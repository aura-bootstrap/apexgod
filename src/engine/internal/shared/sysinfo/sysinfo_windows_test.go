//go:build windows

package sysinfo

import "testing"

func TestParseGPUSample(t *testing.T) {
	cases := []struct {
		name    string
		line    string
		ok      bool
		gpuName string
		sm      float64
		enc     float64
		used    int64
		total   int64
	}{
		{
			name: "正常五字段", line: "NVIDIA GeForce RTX 4060 Ti, 97, 12, 10736, 16380",
			ok: true, gpuName: "NVIDIA GeForce RTX 4060 Ti", sm: 97, enc: 12, used: 10736, total: 16380,
		},
		{
			name: "编码项 N/A 按 0", line: "NVIDIA GeForce RTX 4060 Ti, 50, [N/A], 4000, 16380",
			ok: true, gpuName: "NVIDIA GeForce RTX 4060 Ti", sm: 50, enc: 0, used: 4000, total: 16380,
		},
		{
			name: "显存 Not Supported 按 0", line: "NVIDIA GeForce RTX 4060 Ti, 0, 0, [Not Supported], [Not Supported]",
			ok: true, gpuName: "NVIDIA GeForce RTX 4060 Ti", sm: 0, enc: 0, used: 0, total: 0,
		},
		{
			name: "名称含逗号从右取四数值", line: "NVIDIA, GeForce RTX 4060 Ti, 30, 5, 2000, 16000",
			ok: true, gpuName: "NVIDIA, GeForce RTX 4060 Ti", sm: 30, enc: 5, used: 2000, total: 16000,
		},
		{name: "字段不足拒绝", line: "NVIDIA GeForce RTX 4060 Ti, 97", ok: false},
		{name: "空行拒绝", line: "", ok: false},
		{name: "空名称拒绝", line: " , 97, 12, 10736, 16380", ok: false},
	}
	for _, c := range cases {
		got, ok := parseGPUSample(c.line)
		if ok != c.ok {
			t.Fatalf("%s: ok=%v want %v", c.name, ok, c.ok)
		}
		if !c.ok {
			continue
		}
		if got.name != c.gpuName || got.sm != c.sm || got.encoder != c.enc ||
			got.vramUsedMB != c.used || got.vramTotalMB != c.total {
			t.Fatalf("%s: got %+v", c.name, got)
		}
	}
}