#!/usr/bin/env bash
# cardserver 发布脚本(tasks 6.2):交叉编译唯一静态二进制 → zip(仅 bootstrap)
# → aws lambda update-function-code → 等待生效 → 输出 LastModified。
# 注意:Windows 日常部署以 installer\card_server\deploy.ps1 为准;本脚本供类 Unix 环境使用。
#
#   日常更新:  ./deploy/deploy.sh
#   首次部署:  ./deploy/deploy.sh --first   (机密从同区 SSM SecureString /fengshen-cardkey/* 读取,
#                                           三项齐全则免交互 sam deploy;否则回退 --guided)
#
# 前置:aws cli 已配置有 Lambda/DynamoDB/CFN 权限的凭证;首次另需 sam cli 与 ssm:GetParameter。
set -euo pipefail
cd "$(dirname "$0")/.."

FN=${CARDKEY_FUNCTION:-fengshen-cardkey}
REGION=${AWS_REGION:-ap-east-1}
SSM_PREFIX=${CARDKEY_SSM_PREFIX:-/fengshen-cardkey}

say() { echo "== $*"; }

# 同区 SSM SecureString 读取(失败/不存在时输出空)
# MSYS_NO_PATHCONV:Git Bash 会把 /fengshen-cardkey/x 误转成 Windows 路径导致 ParameterNotFound
ssm_get() {
  MSYS_NO_PATHCONV=1 aws ssm get-parameter --name "$SSM_PREFIX/$1" --with-decryption --region "$REGION" \
    --query 'Parameter.Value' --output text 2>/dev/null | grep -v '^None$' || true
}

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
  say "首次部署(模板 deploy/template.yaml,区=$REGION)"
  # 机密优先级:环境变量 > SSM;三项齐全则免交互,否则回退 --guided 手工输入
  root_pw=${ADMIN_ROOT_PASSWORD:-$(ssm_get admin-root-password)}
  session_key=${SESSION_KEY:-$(ssm_get session-key)}
  master_key=${MASTER_KEY:-$(ssm_get master-key)}
  if [ -n "$root_pw" ] && [ -n "$session_key" ] && [ -n "$master_key" ]; then
    say "机密已从 SSM($SSM_PREFIX)读取,免交互 sam deploy"
    sam deploy --template deploy/template.yaml --stack-name fengshen-cardkey \
      --capabilities CAPABILITY_IAM --region "$REGION" \
      --resolve-s3 --no-confirm-changeset --no-fail-on-empty-changeset \
      --parameter-overrides "AdminRootPassword=$root_pw" "SessionKey=$session_key" "MasterKey=$master_key"
  else
    say "SSM 机密不全(先用 ssm_seed.ps1 种入),回退 sam deploy --guided"
    sam deploy --guided --template deploy/template.yaml --stack-name fengshen-cardkey \
      --capabilities CAPABILITY_IAM --region "$REGION"
  fi
  say "部署后核验:授权码表 TTL 须为 ENABLED"
  ttl=$(aws dynamodb describe-time-to-live --table-name dynamo_fengshen_cardkey --region "$REGION" \
        --query 'TimeToLiveDescription.[AttributeName,TimeToLiveStatus]' --output text)
  [[ "$ttl" == *ENABLED* ]] || { echo "!! 授权码表 TTL 未生效(实际: $ttl)" >&2; exit 1; }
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
