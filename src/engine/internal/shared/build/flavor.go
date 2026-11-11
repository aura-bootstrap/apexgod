// Package build 构建变体。
//
// 统一二进制不再用 ldflags 区分渠道：Flavor 由启动的渠道在运行期设置。
//   - user(默认):发布给最终用户的构建。debug 级日志事件在 emit 源头被丢弃。
//   - internal:开发渠道。保留 debug 事件并额外写 debug 级日志文件。
package build

// Flavor 构建变体;渠道启动时设置为 "internal" 之外的值即按 user 处理。
var Flavor = "user"

// DevelopmentKey 开发渠道本地授权密钥;由 development.key 或环境变量提供，不再由构建注入。
var DevelopmentKey string

// IsInternal 内部版(true 时保留 debug 日志)。
func IsInternal() bool { return Flavor == "internal" }