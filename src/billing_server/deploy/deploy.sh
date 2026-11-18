#!/usr/bin/env bash
# billingserver 发布脚本:交叉编译 billingserver 静态二进制 → zip(仅 bootstrap)
# → aws lambda update-function-code → 等待生效 → 输出 LastModified。
# 注意:Windows 日常部署以 installer\billing_server\deploy.ps1 为准;本脚本供类 Unix 环境使用。
#
#   日常更新:  ./deploy/deploy.sh
#   首次部署:  ./deploy/deploy.sh --first   (机密已内嵌在 prod profile,免交互 sam deploy)
#
# 前置:aws cli 已配置有 Lambda/DynamoDB/CFN 权限的凭证;首次另需 sam cli。
set -euo pipefail
cd "$(dirname "$0")/.."

runtime=${FENGSHEN_SLICER_RUNTIME:-prod}
runtime=${runtime,,}
case "$runtime" in
  test)
    # 选库只认 FENGSHEN_SLICER_RUNTIME;端点/表名/三密钥默认取内嵌 test profile,
    # 换沙盒用 FENGSHEN_SLICER_DDB_ENDPOINT_URL / FENGSHEN_SLICER_DDB_TABLE 覆盖,
    # 沿用沙盒既有随机密钥用 FENGSHEN_SLICER_SECRETS_MASTERKEY / _SESSIONKEY / _ROOTPASSWORD。
    export FENGSHEN_SLICER_RUNTIME=test
    : "${CARDKEY_ADDR:=127.0.0.1:18090}"
    export CARDKEY_ADDR
    go run ./cmd/mktables
    go run ./cmd/backfillcardindex --apply
    exec go run ./cmd/devlocal
    ;;
  prod) ;;
  *) echo "FENGSHEN_SLICER_RUNTIME 仅支持 test/prod: $runtime" >&2; exit 2 ;;
esac

FN=${CARDKEY_FUNCTION:-fengshen-cardkey}
REGION=${AWS_REGION:-ap-east-1}

say() { echo "== $*"; }

say "交叉编译 GOOS=linux GOARCH=arm64 CGO_ENABLED=0"
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o dist/bootstrap ./cmd/billingserver

say "打包 function.zip(仅含 bootstrap)"
python - <<'EOF'
import zipfile
for source, target in (
    ('dist/bootstrap', 'dist/function.zip'),
):
    with zipfile.ZipFile(target, 'w', zipfile.ZIP_DEFLATED) as z:
        z.write(source, 'bootstrap')
    print(f'{target} 就绪')
EOF

if [ "${1:-}" = "--first" ]; then
  say "首次部署(模板 deploy/template.yaml,区=$REGION)"
  # 机密已内嵌在 prod profile,模板只剩 AdminWebOrigin(默认 *),无需 --parameter-overrides。
  sam deploy --template deploy/template.yaml --stack-name fengshen-cardkey \
    --capabilities CAPABILITY_IAM --region "$REGION" \
    --resolve-s3 --no-confirm-changeset --no-fail-on-empty-changeset
  say "部署后核验:redimo 表 TTL 须为 ENABLED"
  ttl=$(aws dynamodb describe-time-to-live --table-name redimo --region "$REGION" \
        --query 'TimeToLiveDescription.[AttributeName,TimeToLiveStatus]' --output text)
  [[ "$ttl" == *ENABLED* ]] || { echo "!! redimo 表 TTL 未生效(实际: $ttl)" >&2; exit 1; }
  say "TTL 核验通过: $ttl;Function URL 入口见 stack 输出(FunctionUrl)"
  exit 0
fi

say "update-function-code → $FN ($REGION)"
aws lambda update-function-code --function-name "$FN" --region "$REGION" \
  --zip-file fileb://dist/function.zip --publish >/dev/null

say "等待生效"
aws lambda wait function-updated --function-name "$FN" --region "$REGION"
aws lambda get-function --function-name "$FN" --region "$REGION" \
  --query 'Configuration.[LastModified,CodeSize,State]' --output text
