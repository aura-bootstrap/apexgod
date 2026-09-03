# card_server 无安装包

card_server 是 AWS Lambda(provided.al2023 单 bootstrap 二进制),不经过 Inno 安装包分发。

- 部署脚本:`src/card_server/deploy/deploy.sh`(构建 zip 直传 update-function-code)
- 构建产物:`release/card_server/function.zip`

详见 `src/card_server/deploy/README.md`。
