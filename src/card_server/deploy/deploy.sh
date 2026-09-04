#!/usr/bin/env bash
# cardserver 发布脚本(tasks 6.2):交叉编译唯一静态二进制 → zip(仅 bootstrap)
# → aws lambda update-function-code → 等待生效 → 输出 LastModified。
#
#   日常更新:  ./deploy/deploy.sh
#   首次部署:  ./deploy/deploy.sh --first   (走 sam deploy --guided,建三表+函数+REST API)
#
# 前置:aws cli 已配置有 Lambda/DynamoDB/CFN 权限的凭证;首次另需 sam cli。
set -euo pipefail
cd "$(dirname "$0")/.."

FN=${CARDKEY_FUNCTION:-fengshen-cardkey}
REGION=${AWS_REGION:-us-east-1}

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
  say "首次部署:sam deploy --guided(模板 deploy/template.yaml)"
  sam deploy --guided --template deploy/template.yaml --stack-name fengshen-cardkey --capabilities CAPABILITY_IAM
  say "完成;REST API 入口(ApiEndpoint)见 stack 输出"
  exit 0
fi

say "update-function-code → $FN ($REGION)"
aws lambda update-function-code --function-name "$FN" --region "$REGION" \
  --zip-file fileb://dist/function.zip --publish >/dev/null

say "等待生效"
aws lambda wait function-updated --function-name "$FN" --region "$REGION"
aws lambda get-function --function-name "$FN" --region "$REGION" \
  --query 'Configuration.[LastModified,CodeSize,State]' --output text
