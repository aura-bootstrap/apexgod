#!/usr/bin/env bash
# cardserver 发布脚本(tasks 6.2):交叉编译唯一静态二进制 → zip(仅 bootstrap)
# → aws lambda update-function-code → 等待生效 → 输出 LastModified。
# 注意:Windows 日常部署以 installer\card_server\deploy.ps1 为准;本脚本供类 Unix 环境使用。
#
#   日常更新:  ./deploy/deploy.sh
#   首次部署:  ./deploy/deploy.sh --first   (走 sam deploy --guided,建三表+函数+Function URL)
#
# 前置:aws cli 已配置有 Lambda/DynamoDB/CFN 权限的凭证;首次另需 sam cli。
set -euo pipefail
cd "$(dirname "$0")/.."

FN=${CARDKEY_FUNCTION:-fengshen-cardkey}
REGION=${AWS_REGION:-ap-east-1}

say() { echo "== $*"; }

say "交叉编译 GOOS=linux GOARCH=arm64 CGO_ENABLED=0"
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o dist/bootstrap ./cmd/cardserver

say "打包 zip(仅 bootstrap)"
python - <<'EOF'
import zipfile
with zipfile.ZipFile('dist/function.zip', 'w', zipfile.ZIP_DEFLATED) as z:
    z.write('dist/bootstrap', 'bootstrap')
print('dist/function.zip 就绪')
EOF

if [ "${1:-}" = "--first" ]; then
  say "首次部署:sam deploy --guided(模板 deploy/template.yaml,区=$REGION)"
  # 显式传区:guided 的默认区取自 aws configure,与下述 TTL 核验/日常更新的 $REGION 可能不一致
  sam deploy --guided --template deploy/template.yaml --stack-name fengshen-cardkey \
    --capabilities CAPABILITY_IAM --region "$REGION"
  say "部署后核验:卡密表 TTL 须为 ENABLED"
  ttl=$(aws dynamodb describe-time-to-live --table-name dynamo_fengshen_cardkey --region "$REGION" \
        --query 'TimeToLiveDescription.[AttributeName,TimeToLiveStatus]' --output text)
  [[ "$ttl" == *ENABLED* ]] || { echo "!! 卡密表 TTL 未生效(实际: $ttl)" >&2; exit 1; }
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
