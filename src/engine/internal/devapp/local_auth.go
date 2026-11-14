package devapp

// 开发版本地授权接线(spec 需求 5.2/5.3、tasks T4.02-T4.04)。
//
// 开发版传统模式没有远端 cardkey 激活门禁:运行不以授权为闸(engine.Run 传 vf=nil)、
// /api/cardkey/* 路由不挂载(见 v3_api_test「development activation route must not exist」)、
// 前端亦明示「内部版:无授权概念,不连服务器」。因此开发版的「授权」收敛为一条本地判据:
// 这是合法构建的内部版(build.DevelopmentKey 在场)且已就地绑定本机设备身份。本文件把该
// 判据接进引擎——启动时本地自绑(零 billing/cardkey 云往返),就绪检查供依赖详单/门禁消费。

import (
	"context"
	"fmt"
	"os"

	"fengshen-slicer/engine/internal/dev/cardkey"
)

// ensureLocalAuth 启动时就地把开发密钥与本机设备身份绑定落盘(T4.04,幂等、零远端)。
// 非 internal 构建(无开发密钥)跳过;绑定失败不阻断启动(开发版无授权闸),仅向 stderr 告警,
// 之后 localAuthReady 会如实报未就绪。
func (s *server) ensureLocalAuth() {
	if s.developmentKey == "" {
		return
	}
	if _, err := cardkey.ActivateLocalLicense(s.cfgRoot(), s.developmentKey); err != nil {
		fmt.Fprintln(os.Stderr, "本地授权绑定失败(开发版仍可运行,授权就绪检查将报未就绪):", err)
	}
}

// localAuthReady 本地授权就绪判据(T4.02):开发密钥在场 + 本机设备身份可读 + 本地授权记录
// 与两者一致即就绪。纯本地读、不创建、不连任何远端;失败时返回中文原因,供依赖详单/门禁
// 经 err.Error() 直接展示(见 internal/deps localProbe)。
func (s *server) localAuthReady(_ context.Context) error {
	if s.developmentKey == "" {
		return fmt.Errorf("%w: 开发渠道缺少 development.key（或 %s），本地授权不可用", cardkey.ErrLocalAuthNoKey, developmentKeyEnv)
	}
	_, err := cardkey.ValidateLocalLicense(s.cfgRoot(), s.developmentKey)
	return err
}
