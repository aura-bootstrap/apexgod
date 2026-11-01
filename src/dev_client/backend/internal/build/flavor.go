// Package build 构建变体(编译期注入,不可运行时切换)。
//
// 两种 flavor:
//   - user(默认):发布给最终用户的构建。debug 级日志事件在 emit 源头被丢弃,
//     SSE 不携带 debug 条目,本地日志文件只保留 info/warn/error。
//   - internal:内部诊断构建。保留 debug 事件并额外写 debug 级日志文件。
//
// 注入方式:
//
//	go build -ldflags "-X fengshen-slicer/internal/build.Flavor=internal" ./cmd/fengshen-engine
package build

// Flavor 构建变体;ldflags -X 注入 "internal" 得内部版,其余一律视为 user。
var Flavor = "user"

// DevelopmentKey 仅由开发版发布构建注入;运行时沙盒可用环境变量覆盖。
var DevelopmentKey string

// IsInternal 内部版(true 时保留 debug 日志)。
func IsInternal() bool { return Flavor == "internal" }
