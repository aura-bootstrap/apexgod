#!/usr/bin/env bash
# billingserver 发布脚本:交叉编译 billingserver/generationauth 静态二进制 → 各自 zip(仅 bootstrap)
# → aws lambda update-function-code → 等待生效 → 输出 LastModified。
# 注意:Windows 日常部署以 installer\billing_server\deploy.ps1 为准;本脚本供类 Unix 环境使用。
#
#   日常更新:  ./deploy/deploy.sh
#   首次部署:  ./deploy/deploy.sh --first   (机密从同区 SSM SecureString /fengshen-cardkey/* 读取,
#                                           三项齐全则免交互 sam deploy;否则回退 --guided)
#
# 前置:aws cli 已配置有 Lambda/DynamoDB/CFN 权限的凭证;首次另需 sam cli 与 ssm:GetParameter。
set -euo pipefail
cd "$(dirname "$0")/.."

runtime=${FENGSHEN_SLICER_RUNTIME:-prod}
runtime=${runtime,,}
case "$runtime" in
  test)
    : "${DDB_ENDPOINT:=http://127.0.0.1:8000}"
    : "${CARDKEY_ADDR:=127.0.0.1:18090}"
    : "${ADMIN_ROOT_PASSWORD:=qweasdzx}"
    : "${SESSION_KEY:=fedcba9876543210fedcba9876543210}"
    : "${MASTER_KEY:=0123456789abcdef0123456789abcdef}"
    : "${DEVELOPMENT_KEY:=00112233445566778899aabbccddeeff}"
    : "${DEEPSEEK_SECRET_ARN:=sandbox:deepseek}"
    : "${MINIMAX_SECRET_ARN:=sandbox:minimax}"
    : "${VOLCANO_HIGHLIGHT_SECRET_ARN:=sandbox:highlight-volcano}"
    : "${DEEPSEEK_HIGHLIGHT_SECRET_ARN:=sandbox:highlight-deepseek}"
    export DDB_ENDPOINT CARDKEY_ADDR ADMIN_ROOT_PASSWORD SESSION_KEY MASTER_KEY DEVELOPMENT_KEY DEEPSEEK_SECRET_ARN MINIMAX_SECRET_ARN VOLCANO_HIGHLIGHT_SECRET_ARN DEEPSEEK_HIGHLIGHT_SECRET_ARN
    go run ./cmd/mktables
    go run ./cmd/backfillcardindex --apply
    exec go run ./cmd/devlocal
    ;;
  prod) ;;
  *) echo "FENGSHEN_SLICER_RUNTIME 仅支持 test/prod: $runtime" >&2; exit 2 ;;
esac

FN=${CARDKEY_FUNCTION:-fengshen-cardkey}
GENERATION_AUTH_FN=${GENERATION_AUTH_FUNCTION:-fengshen-generation-auth}
HIGHLIGHT_AUTH_FN=${HIGHLIGHT_AUTH_FUNCTION:-fengshen-highlight-auth}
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
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o dist/bootstrap ./cmd/billingserver
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o dist/generationauth-bootstrap ./cmd/generationauth
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o dist/highlightauth-bootstrap ./cmd/highlightauth

say "打包 function.zip、generationauth.zip 与 highlightauth.zip(各仅含 bootstrap)"
python - <<'EOF'
import zipfile
for source, target in (
    ('dist/bootstrap', 'dist/function.zip'),
    ('dist/generationauth-bootstrap', 'dist/generationauth.zip'),
    ('dist/highlightauth-bootstrap', 'dist/highlightauth.zip'),
):
    with zipfile.ZipFile(target, 'w', zipfile.ZIP_DEFLATED) as z:
        z.write(source, 'bootstrap')
    print(f'{target} 就绪')
EOF

if [ "${1:-}" = "--first" ]; then
  say "首次部署(模板 deploy/template.yaml,区=$REGION)"
  # 机密优先级:环境变量 > SSM;三项齐全则免交互,否则回退 --guided 手工输入
  root_pw=${ADMIN_ROOT_PASSWORD:-$(ssm_get admin-root-password)}
  session_key=${SESSION_KEY:-$(ssm_get session-key)}
  master_key=${MASTER_KEY:-$(ssm_get master-key)}
  if [ -n "$root_pw" ] && [ -n "$session_key" ] && [ -n "$master_key" ]; then
    say "机密已从 SSM($SSM_PREFIX)读取,免交互 sam deploy"
    # sam 拒绝 "Key=" 形式的空值 override;模板对三项 ARN 已有 Default '',
    # 故 bootstrap 阶段省略不传,回填阶段才追加。
    overrides=("AdminRootPassword=$root_pw" "SessionKey=$session_key" "MasterKey=$master_key")
    if [[ -n "${GENERATION_API_ROLE_ARN:-}" ]]; then
      overrides+=("GenerationApiRoleArn=$GENERATION_API_ROLE_ARN")
    fi
    if [[ -n "${DEEPSEEK_SECRET_ARN:-}" ]]; then
      overrides+=("DeepSeekSecretArn=$DEEPSEEK_SECRET_ARN")
    fi
    if [[ -n "${MINIMAX_SECRET_ARN:-}" ]]; then
      overrides+=("MiniMaxSecretArn=$MINIMAX_SECRET_ARN")
    fi
    if [[ -n "${VOLCANO_HIGHLIGHT_SECRET_ARN:-}" ]]; then
      overrides+=("VolcanoHighlightSecretArn=$VOLCANO_HIGHLIGHT_SECRET_ARN")
    fi
    if [[ -n "${DEEPSEEK_HIGHLIGHT_SECRET_ARN:-}" ]]; then
      overrides+=("DeepSeekHighlightSecretArn=$DEEPSEEK_HIGHLIGHT_SECRET_ARN")
    fi
    sam deploy --template deploy/template.yaml --stack-name fengshen-cardkey \
      --capabilities CAPABILITY_IAM --region "$REGION" \
      --resolve-s3 --no-confirm-changeset --no-fail-on-empty-changeset \
      --parameter-overrides "${overrides[@]}"
  else
    say "SSM 机密不全(先用 ssm_seed.ps1 种入),回退 sam deploy --guided"
    sam deploy --guided --template deploy/template.yaml --stack-name fengshen-cardkey \
      --capabilities CAPABILITY_IAM --region "$REGION"
  fi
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

say "update-function-code → $GENERATION_AUTH_FN ($REGION)"
aws lambda update-function-code --function-name "$GENERATION_AUTH_FN" --region "$REGION" \
  --zip-file fileb://dist/generationauth.zip --publish >/dev/null

say "update-function-code → $HIGHLIGHT_AUTH_FN ($REGION)"
aws lambda update-function-code --function-name "$HIGHLIGHT_AUTH_FN" --region "$REGION" \
  --zip-file fileb://dist/highlightauth.zip --publish >/dev/null

say "等待生效"
aws lambda wait function-updated --function-name "$FN" --region "$REGION"
aws lambda wait function-updated --function-name "$GENERATION_AUTH_FN" --region "$REGION"
aws lambda wait function-updated --function-name "$HIGHLIGHT_AUTH_FN" --region "$REGION"
aws lambda get-function --function-name "$FN" --region "$REGION" \
  --query 'Configuration.[LastModified,CodeSize,State]' --output text
aws lambda get-function --function-name "$GENERATION_AUTH_FN" --region "$REGION" \
  --query 'Configuration.[LastModified,CodeSize,State]' --output text
aws lambda get-function --function-name "$HIGHLIGHT_AUTH_FN" --region "$REGION" \
  --query 'Configuration.[LastModified,CodeSize,State]' --output text
