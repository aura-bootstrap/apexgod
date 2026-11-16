package domain

// 中心契约镜像守护(Req 6.3):modelclient/highlightdomain 是 highlight/domain 的
// 客户端侧副本,两者必须逐字节相同——引擎冻结的快照与客户端解出的快照一旦分叉,
// 校验会在运行期才炸。比对原始字节(含行尾),不做归一:副本是拷贝而非移植,
// 行尾漂移本身就是拷贝纪律被破坏的信号。
//
// models.go / summary.go 刻意不是副本:引擎侧多承载每集保底所需的
// CandidateFallback / FallbackHighlights / CandidateFallbackEvents,客户端不消费。
// 它们不进本表,新增副本文件必须先登记。

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

var highlightDomainMirrors = []string{
	"analysis_chain.go",
	"analysis_versions.go",
	"audio_features.go",
	"center_execution.go",
	"execution_route.go",
	"export_policy.go",
}

func TestHighlightDomainMirrorsAreByteIdentical(t *testing.T) {
	for _, name := range highlightDomainMirrors {
		t.Run(name, func(t *testing.T) {
			local, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			mirrorPath := filepath.Join("..", "..", "modelclient", "highlightdomain", name)
			mirror, err := os.ReadFile(mirrorPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(local, mirror) {
				t.Fatalf("%s 与 %s 不再逐字节相同:副本纪律被破坏,须同步两侧", name, mirrorPath)
			}
		})
	}
}

// 非副本文件必须持续存在且持续分叉,否则本表的覆盖面声明失效:要么副本被误删,
// 要么引擎侧保底字段被误同步进客户端。
func TestHighlightDomainNonMirrorsStayDivergent(t *testing.T) {
	for _, name := range []string{"models.go", "summary.go"} {
		t.Run(name, func(t *testing.T) {
			local, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			mirrorPath := filepath.Join("..", "..", "modelclient", "highlightdomain", name)
			mirror, err := os.ReadFile(mirrorPath)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(local, mirror) {
				t.Fatalf("%s 已与客户端副本同构:每集保底字段不应下发客户端,须复核是否误同步", name)
			}
		})
	}
}
