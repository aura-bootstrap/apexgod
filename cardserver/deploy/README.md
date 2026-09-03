# cardserver 部署(deploy/)

## 首次部署(一次性)

1. 配好 aws cli 凭证(需 Lambda + DynamoDB + CloudFormation 权限),装 sam cli。
2. 运行:

   ```bash
   ./deploy/deploy.sh --first
   ```

   `sam deploy --guided` 会询问 stack 参数:
   - `AdminToken`:/admin/* 的 Bearer 口令(≥16 位,随机生成)
   - `MasterKey`:32 字节随机串(或 base64(32 字节))——param_key 信封加密主密钥,泄露=全部参数包可解
   - `AdminWebOrigin`:管理端 Web 托管源;未定先 `*`,上线后收紧

   完成后 Outputs 里的 `FunctionUrl` 就是客户端与管理端共用入口。

3. 连通性验证:`CARDKEY_URL=<FunctionUrl> ADMIN_TOKEN=<同上> ./test/smoke.sh`

## 日常更新(秒级生效)

```bash
./deploy/deploy.sh
```

交叉编译 → zip(仅 bootstrap)→ update-function-code → 等待 active → 打印 LastModified。

## 环境变量轮换

- 轮换 `ADMIN_TOKEN` / `MASTER_KEY`:改参数后 `sam deploy`(非 guided,直接 `sam deploy --parameter-overrides AdminToken=... MasterKey=...`)。
- ⚠️ `MASTER_KEY` 轮换后,**存量卡密的 param_key_enc 全部解不开**(verify-task 返回 SERVER_BUSY)。轮换=全部用户重新激活。非泄露事故不要轮换。

## 回滚

`dist/function.zip` 每次发布覆盖;回滚 = 把上一个可用 zip 重传:

```bash
aws lambda update-function-code --function-name fengshen-cardkey --zip-file fileb://<旧zip> --publish
```

建议每次发布留档:`cp dist/function.zip dist/function.$(date +%Y%m%d%H%M%S).zip`。

## 表与数据

- 双表由模板创建(`dynamo_fengshen_cardkey` + `_audit`),按需计费,TTL 属性 `ttl`(限频/nonce 行自动清理)。
- 卡密行本身不写 TTL(生命周期由 expires_at 惰性判定,见 design)。
