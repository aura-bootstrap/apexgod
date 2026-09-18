#!/usr/bin/env bash
# billingserver 线上冒烟:对真 Function URL 端点跑「两级管理员登录 + 业务全链」。
#   admin 登录 → generate → activate → verify-task(解包核对)→ ban(verify 拒)
#   → unban(verify 通)→ 审计链(含 actor=真实用户名,留痕到人)。
# 用法:
#   CARDKEY_URL=https://xxx.lambda-url.ap-east-1.on.aws \
#   ADMIN_USER=<admin账号> ADMIN_PASS=<密码> ./test/smoke.sh
#   ⚠️ ADMIN_USER 可用 admin 或 root 角色(root 拥有所有功能管理权)。
# ⚠️ 会真实生成一张卡并封/解封,审计留痕(batch=online-smoke)。
set -euo pipefail
cd "$(dirname "$0")/.."
export PYTHONUTF8=1 PYTHONIOENCODING=utf-8   # 中文 Windows:强制 python 以 UTF-8 读写,否则解包步骤的中文参数(src_dir 剧名)按 GBK 解码致 json 解析失败

BASE=${CARDKEY_URL:?须设 CARDKEY_URL(Lambda Function URL 端点,无阶段前缀)}
BASE=${BASE%/}
AUSER=${ADMIN_USER:?须设 ADMIN_USER(admin 角色账号)}
APASS=${ADMIN_PASS:?须设 ADMIN_PASS}

jget() { python -c "import sys,json; d=json.load(sys.stdin); print(eval(sys.argv[1]))" "$1"; }
fail() { echo "!! $*" >&2; exit 1; }
assert() {
  local r="$1" want="$2" got
  if [ "$want" = OK ]; then
    got=$(echo "$r" | jget "d['ok']")
    [ "$got" = "True" ] || fail "期望 ok=true,实际: $r"
  else
    got=$(echo "$r" | jget "d.get('code','')")
    [ "$got" = "$want" ] || fail "期望 code=$want,实际: $r"
  fi
  echo "   ok($want)"
}

echo "== 登录(admin:$AUSER)"
r=$(curl -s -X POST "$BASE/admin/login" -d "{\"username\":\"$AUSER\",\"password\":\"$APASS\"}")
assert "$r" OK
TOK=$(echo "$r" | jget "json.loads(d['message'])['token']")
ROLE=$(echo "$r" | jget "json.loads(d['message'])['role']")
{ [ "$ROLE" = admin ] || [ "$ROLE" = root ]; } || fail "冒烟须用 admin/root 角色账号(当前 role=$ROLE)"
AUTH="Authorization: Bearer $TOK"
echo "   登录 OK(role=$ROLE)"

TS=$(date +%s); N=0
nonce() { N=$((N+1)); echo "online-smoke-$N-$RANDOM-$(date +%s%N)"; }

echo "== 生成(batch=online-smoke)"
r=$(curl -s -X POST -H "$AUTH" "$BASE/admin/cards/generate" \
  -d '{"count":1,"batch":"online-smoke","valid_days":1,"note":"线上冒烟,可封"}')
assert "$r" OK
KEY=$(echo "$r" | jget "d['message'].split('\n')[0]")
echo "   授权码 $KEY"

env_json() { echo "{\"action\":\"$1\",\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$(date +%s),\"nonce\":\"$(nonce)\"}}"; }

echo "== 激活 → verify → verify-task"
MH=$(printf 'D%.0s' $(seq 1 64))   # 服务端归一为大写 canonical(大小写互通),与真实客户端 MachineID 一致
r=$(curl -s "$BASE/" -d "$(env_json activate)"); assert "$r" OK
PKEY=$(echo "$r" | jget "d['param_key']")
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" OK
N1=$(nonce)
r=$(curl -s "$BASE/" -d "{\"action\":\"verify-task\",\"task_info\":{\"band\":true,\"target\":100},\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$(date +%s),\"nonce\":\"$N1\"}}")
if echo "$r" | jget "d.get('code','')" 2>/dev/null | grep -q NO_PARAMS; then
  echo "   参数库未配置(NO_PARAMS)——跳过解包核对,先用 admin 账号 PUT /admin/params"
else
  assert "$r" OK
  VER=$(echo "$r" | jget "d['param_version']")
  echo "$r" | jget "json.dumps(d['param_pack'])" | go run ./cmd/unpack "$PKEY" "$KEY" "$N1" "$VER" \
    | python -c "import sys,json; d=json.load(sys.stdin); assert 'concat' in d and 'params' in d, d; print('   解包 ok,段齐全')"
fi

echo "== 封 → verify 拒 → 解封 → verify 通"
r=$(curl -s -X POST -H "$AUTH" "$BASE/admin/cards/$KEY/ban" -d '{"reason":"线上冒烟"}')
assert "$r" OK
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" CARD_BANNED
r=$(curl -s -X POST -H "$AUTH" "$BASE/admin/cards/$KEY/unban" -d '{"reason":"冒烟恢复"}')
assert "$r" OK
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" OK

echo "== 审计链(含 actor=真实用户名)"
r=$(curl -s -H "$AUTH" "$BASE/admin/audit?card_key=$KEY")
assert "$r" OK
for a in activate ban unban; do echo "$r" | grep -q "$a" || fail "审计缺 $a: $r"; done
echo "$r" | grep -q "$AUSER" || fail "审计 actor 未记真实用户名: $r"
echo "   审计含 activate/ban/unban 且 actor=$AUSER"

echo; echo "== 线上冒烟全部通过($BASE)"
