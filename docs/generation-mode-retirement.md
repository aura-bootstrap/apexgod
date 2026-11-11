# 生成模式退役说明（本版本）

本版本起产品只提供传统切片模式。AI/V3 视频生成模式的入口被隐藏、写路径被禁用，但实现、协议、存储与配置全部保留，供未来重新启用。

## 行为

- 客户端启动固定 `traditional`，忽略持久化的 AI 模式；工作模式胶囊保留外观但不可切换。
- 引擎 `POST /api/mode {"mode":"ai"}` 返回 `410 {"error":"generation_mode_disabled"}`，进程模式不变。
- AI/V3 专属路由（`/api/v3/config`、`/api/templates*`、`/api/generation/status`、`generation-config` 写入、任务下载等）在开关关闭时统一返回 410。
- 传统切片、卡密、模型中心、高光转写/评分、字体、融合素材与 ffmpeg 不受影响。

## 兼容开关

- 引擎各 server 包内 `generationModeAvailable`（默认 `false`）是唯一开关。
- 打开后原 AI handler 恢复注册，协议/数据库/配置无需迁移。
- 服务端 `generationapi` 通过 `FENGSHEN_GENERATION_MODE=enabled` 恢复；缺省禁用，`/v1/health` 与旧 job 读取仍可用。`generationworker` 同样以该环境变量恢复。

## 数据保留（只读）

`v3store` 数据库、`repository.json`、`generation-config.json`、`highlight-config.json`、`highlight-secrets/`、旧任务与模板均原样保留；禁用期间不迁移、不删除、不写新 revision。安装升级也不会清理这些文件。

## 发布与回滚

- 生成模式可用版本的最后提交为 `switch-mod` 标签。
- 回滚：检出 `switch-mod` 或回退到对应安装包即可恢复生成模式。
- 恢复演练要求：打开兼容开关后旧 AI 任务可读、可新建，无需数据迁移。

## 验证

- `scripts/test.bat`：go vet + 全量 go test + 三渠道冒烟。
- `tests/engine_smoke.ps1`：user/dev AI 切换与 V3 路由 410，admin 路由隔离，传统字体与健康接口正常。
- 服务端 `internal/api` 禁用测试：创建/上传/取消返回 410。