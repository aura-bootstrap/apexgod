// Package license 授权席位桩：界面与数据层挂载点已就绪，激活/校验逻辑后续实现。
package license

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Status 授权状态（当前为桩数据，不做真实性校验）。
type Status struct {
	Plan    string `json:"plan"`    // trial | pro | enterprise
	Seats   int    `json:"seats"`   // 授权席位数
	Used    int    `json:"used"`    // 已激活设备数
	Expires string `json:"expires"` // 到期日 YYYY-MM，空=永久/试用
}

// Load 读取 exe 旁 license.json；文件缺失/损坏时返回试用态。
// TODO(授权实现方): 在此挂载激活码校验、机器码绑定、离线激活文件验签。
// 桩阶段不做任何功能限制，全部功能可用。
func Load(exeDir string) Status {
	st := Status{Plan: "trial"}
	data, err := os.ReadFile(filepath.Join(exeDir, "license.json"))
	if err != nil {
		return st
	}
	var raw Status
	if err := json.Unmarshal(data, &raw); err != nil {
		return st
	}
	if raw.Plan == "" {
		raw.Plan = "trial"
	}
	return raw
}
