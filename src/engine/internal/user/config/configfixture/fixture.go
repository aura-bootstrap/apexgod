// Package configfixture 承载用户版完整出厂配方的测试基线,只供测试引用。
// 与开发版 configfixture 同名同形(FullConfig/FullCoreProfile),使 dev/user
// 镜像测试文件在导入归一后逐字一致;用户版生产默认当前仍是完整保守配方,
// 故直接委托。若日后用户版默认也瘦身,须在此固化字面量快照(参照 dev 侧)。
package configfixture

import "fengshen-slicer/engine/internal/user/config"

func FullConcurrency() config.ConcurrencyCfg {
	return config.DefaultConcurrency()
}

func FullCoreProfile() *config.CoreProfile {
	return config.DefaultCoreProfile()
}

func FullConfig() *config.Config {
	return config.Default()
}