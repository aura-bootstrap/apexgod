# billingserver 部署(deploy/)

## 首次部署(一次性)

1. 配好 aws cli 凭证(需 Lambda + DynamoDB + CloudFormation 权限),装 sam cli。
2. 运行:

   ```bash
   ./deploy/deploy.sh --first
   ```

   模板只剩一个 stack 参数:`AdminWebOrigin`(管理端 Web 托管源;未定先 `*`,上线后收紧)。
   运行环境由函数环境变量 `FENGSHEN_SLICER_RUNTIME=prod` 选中,表名与三密钥全部内嵌在
   `internal/runtime/config/runtime/prod/*.yaml`(仓库 private),部署期不再注入机密:
   - `secrets.rootPassword`:超级管理员 root 初始密码(部署期幂等种入;首次登录后请改密)
   - `secrets.sessionKey`:会话令牌 HMAC 签名密钥,泄露=可伪造会话,轮换会使全部会话失效
   - `secrets.masterKey`:param_key 信封加密主密钥,泄露=全部参数包可解

   完成后 Outputs 里的 `FunctionUrl` 就是客户端与管理端共用入口(Lambda Function URL,无阶段前缀,结尾不加斜杠)。

3. 连通性验证:`CARDKEY_URL=<FunctionUrl> ADMIN_USER=root ADMIN_PASS=<初始密码> ./test/smoke.sh`(脚本先登录换会话令牌再跑管理用例;⚠️ root 只管账号,业务用例会 FORBIDDEN,建议先建 admin 账号再跑)

## 日常更新(秒级生效)

```bash
./deploy/deploy.sh
```

交叉编译 → zip(仅 bootstrap)→ update-function-code → 等待 active → 打印 LastModified。

## 密钥轮换(改内嵌配置后重新部署)

- `secrets.sessionKey` 轮换:改 `config/runtime/prod/secrets.yaml` → 重新部署 → **全部在线会话立即失效**(需重新登录)。疑似泄露时轮换。
- `secrets.rootPassword` 仅**首次**种入 root 时生效(root 已存在则幂等忽略)。root 改密走管理端「修改密码」;恢复 root = 删账户表 `root` 行后重部署。
- ⚠️ `secrets.masterKey` 轮换后,**存量授权码的 param_key_enc 全部解不开**(verify-task 返回 SERVER_BUSY)。轮换=全部用户重新激活。非泄露事故不要轮换。
- prod 拒绝一切 `FENGSHEN_SLICER_*` 覆盖键,密钥只能改文件;test profile 才允许 `FENGSHEN_SLICER_SECRETS_*` 覆盖(沙盒沿用既有随机密钥)。

## 回滚

`dist/function.zip` 每次发布覆盖;回滚 = 把上一个可用 zip 重传:

```bash
aws lambda update-function-code --function-name fengshen-cardkey --zip-file fileb://<旧zip> --publish
```

建议每次发布留档:`cp dist/function.zip dist/function.$(date +%Y%m%d%H%M%S).zip`。

## 表与数据

- 三表由模板创建(`dynamo_fengshen_cardkey` + `_audit` + `dynamo_fengshen_admin_user`),按需计费;授权码表 TTL 属性 `ttl`(限频/nonce 行自动清理)。
- 授权码行本身不写 TTL(生命周期由 expires_at 惰性判定,见 design)。
