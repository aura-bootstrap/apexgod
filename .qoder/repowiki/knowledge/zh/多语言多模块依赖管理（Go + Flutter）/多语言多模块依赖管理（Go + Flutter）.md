---
kind: dependency_management
name: 多语言多模块依赖管理（Go + Flutter）
category: dependency_management
scope:
    - '**'
source_files:
    - src/card_server/go.mod
    - src/card_server/go.sum
    - src/dev_client/backend/go.mod
    - src/dev_client/backend/go.sum
    - src/user_client/backend/go.mod
    - src/user_client/backend/go.sum
    - src/admin_client/pubspec.yaml
    - src/admin_client/pubspec.lock
    - src/dev_client/frontend/pubspec.yaml
    - src/dev_client/frontend/pubspec.lock
    - src/user_client/frontend/pubspec.yaml
    - src/user_client/frontend/pubspec.lock
---

## 1. 使用的系统与工具

仓库包含三个独立的 Go 后端/工具与三个 Flutter 前端工程，分别采用各自语言的官方包管理器进行依赖声明与锁定：
- **Go**：使用 `go.mod` / `go.sum` 管理依赖，每个子项目独立一个 module。
- **Flutter/Dart**：使用 `pubspec.yaml` + `pubspec.lock` 管理依赖，每个 Flutter 工程独立维护。

没有发现统一的私有 Go 模块代理或 Dart 私有仓库配置；所有第三方依赖均来自公共源（`golang.org/x/*`、`github.com/aws/*`、`modernc.org/sqlite`、`pub.dev` 等）。

## 2. 关键文件

- `src/card_server/go.mod`、`src/card_server/go.sum`：card_server（AWS Lambda + DynamoDB 服务端）的依赖定义，仅依赖 AWS SDK v2 系列。
- `src/dev_client/backend/go.mod`、`src/dev_client/backend/go.sum`：开发版引擎后端的依赖，核心为 `modernc.org/sqlite` 与 `golang.org/x/image`。
- `src/user_client/backend/go.mod`、`src/user_client/backend/go.sum`：用户版引擎后端，依赖与开发版完全一致。
- `src/admin_client/pubspec.yaml`、`src/admin_client/pubspec.lock`：管理端 Flutter 应用依赖。
- `src/dev_client/frontend/pubspec.yaml`、`src/dev_client/frontend/pubspec.lock`：开发版前端壳。
- `src/user_client/frontend/pubspec.yaml`、`src/user_client/frontend/pubspec.lock`：用户版前端壳。

## 3. 架构与约定

### Go 部分
- **多 Module 结构**：`card_server`、`dev_client/backend`、`user_client/backend` 各自是独立的 Go module，module path 分别为 `fengshen-slicer/cardserver` 和 `fengshen-slicer`。它们之间不互相 import，而是通过二进制产物协作。
- **Go 版本统一**：全部使用 `go 1.25.x`（card_server 为 `go 1.25`，另两个为 `go 1.25.0`），保证构建一致性。
- **无 vendor 目录**：未使用 `go mod vendor`，依赖由 go toolchain 自动下载并缓存到本地 GOPATH 缓存。
- **间接依赖显式化**：`go.mod` 中通过 `// indirect` 标记了非直接引入的传递依赖，便于审计。
- **无 GOPRIVATE / 私有代理**：未发现 `.env`、`.gitconfig` 或 CI 脚本中的 `GOPROXY`、`GOPRIVATE` 设置，所有依赖均从公网拉取。

### Flutter 部分
- **每端独立 pubspec**：admin_client、dev_client/frontend、user_client/frontend 各自维护自己的 `pubspec.yaml`，不存在共享的 Flutter package。
- **SDK 约束**：admin_client 使用 `sdk: ^3.12.0`，另外两个前端使用 `sdk: ^3.9.0`，体现不同客户端对 Dart SDK 版本的差异化要求。
- **禁止发布到 pub.dev**：所有 Flutter 工程的 `publish_to: 'none'`，表明这些是内部私有应用，不会作为公开包发布。
- **依赖版本策略**：主要依赖使用 caret 语义化版本（如 `http: ^1.2.0`、`file_selector: ^1.0.3`），允许小版本升级；同时存在 `pubspec.lock` 锁定具体解析结果。
- **无自定义 pub 源**：未发现 `pubspec.yaml` 中的 `dependency_overrides` 或全局 `~/.pub-cache/hosted` 私有镜像配置。

## 4. 约定与约束

- **每个子项目独立锁定**：Go 与 Flutter 均以“每个工程一份 lockfile”的方式管理依赖，跨工程不共享 lockfile。
- **Go 依赖来源限定于公共 Go 模块代理**：当前所有 require 条目均为 `golang.org`、`github.com`、`modernc.org` 等公共域名，未出现私有 Go 模块路径。
- **Flutter 依赖来自 pub.dev 公共源**：未发现 `pubspec.yaml` 中配置 `hosted:` 或 `git:` 指向私有仓库，所有第三方包均来自 `pub.dev`。
- **安装包产物与源码分离**：`installer/` 下的 Inno Setup 脚本（`setup.iss`、`make.ps1`）负责将编译产物打包为 Windows 安装程序，但安装包本身不包含依赖管理逻辑——依赖在构建阶段已由 Go/Flutter 工具链解析。
- **仓库内已预置的二进制依赖**：`src/user_client/backend/bin/ffmpeg.exe`、`ffprobe.exe` 以及 `warehouse/` 下的 `.exe` 安装包属于外部二进制制品，不属于包管理器管理的依赖，需人工更新。
- **无自动化依赖升级流程**：仓库中未发现 Dependabot、Renovate 或其他自动化 PR 配置文件，依赖升级需手动编辑 `go.mod` / `pubspec.yaml` 并重新生成 lockfile。