#!/usr/bin/env bash
# cardserver 本地冒烟(tasks 1.6 / 2.6 / 3.10 / 4.8 / 5.4):
#   devlocal + DynamoDB Local 全链——管理端全路由 + 客户端 activate/verify/verify-task
#   (band 两档解包核对) + 解绑重激活 + 封/解封。
# 前置:docker run -d --name ddb-local-cardkey -p 8000:8000 amazon/dynamodb-local
set -euo pipefail
cd "$(dirname "$0")/.."

export DDB_ENDPOINT=${DDB_ENDPOINT:-http://127.0.0.1:8000}
export ADMIN_TOKEN=${ADMIN_TOKEN:-smoke-admin-token}
export MASTER_KEY=${MASTER_KEY:-0123456789abcdef0123456789abcdef}
BASE="http://127.0.0.1:18090"

say()  { echo; echo "== $*"; }
jget() { python -c "import sys,json; d=json.load(sys.stdin); print(eval(sys.argv[1]))" "$1"; }
fail() { echo "!! $*" >&2; exit 1; }
# assert_code <预期 code 或 OK> <<<响应
assert() { # assert <响应> <预期:"OK" 或错误码>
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

say "建表(幂等)"
go run ./cmd/mktables

say "起 devlocal"
BIN="$(mktemp -u --suffix=.exe)"
go build -o "$BIN" ./cmd/devlocal
"$BIN" & SRV=$!
trap 'kill $SRV 2>/dev/null || true; rm -f "$BIN"' EXIT
for i in $(seq 1 20); do curl -sf -o /dev/null -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/projects" && break || sleep 0.3; done
TS=$(date +%s); N=0
nonce() { N=$((N+1)); echo "smoke-$N-$RANDOM"; }

say "1.6 未知 action → BAD_REQUEST"
r=$(curl -s "$BASE/" -d "{\"project\":\"fengshen\",\"action\":\"bogus\",\"auth\":{\"card_key\":\"AAAA-BBBB-CCCC-DDDD\",\"machine_hash\":\"m\",\"ts\":$TS,\"nonce\":\"$(nonce)\"}}")
assert "$r" BAD_REQUEST

say "5.4 管理端:无 token 拒 / projects / generate / list / get"
r=$(curl -s "$BASE/admin/projects"); assert "$r" UNAUTHORIZED
r=$(curl -s -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/projects"); assert "$r" OK
echo "$r" | grep -q fengshen || fail "projects 缺 fengshen: $r"
r=$(curl -s -X POST -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/cards/generate" \
  -d '{"project":"fengshen","count":2,"batch":"smoke","valid_days":30,"note":"冒烟"}')
assert "$r" OK
KEY=$(echo "$r" | jget "d['message'].split('\n')[0]")
echo "   卡密 $KEY"
r=$(curl -s -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/cards?project=fengshen&batch=smoke")
assert "$r" OK; echo "$r" | grep -q "$KEY" || fail "列表缺卡: $r"
r=$(curl -s -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/cards/$KEY?project=fengshen")
assert "$r" OK
r=$(curl -s -X POST -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/cards/$KEY/ban" -d '{"project":"fengshen"}')
assert "$r" BAD_REQUEST; echo "   原因必填生效"

say "5.4 参数库:PUT → GET"
r=$(curl -s -X PUT -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/params" -d '{
  "project":"fengshen",
  "payload":{"concat":{"target_length":3600},"clip":{"min_sec":1},
             "params":{"bar_alpha":{"min":30,"max":60},"bar_height":{"min":2,"max":5},"noise":{"min":1,"max":3}}}}')
assert "$r" OK
r=$(curl -s -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/params?project=fengshen")
assert "$r" OK; echo "$r" | grep -q target_length || fail "参数读回异常: $r"

env_json() { # env_json <action> [task_info]
  local ti=""; [ $# -ge 2 ] && ti=",\"task_info\":$2"
  echo "{\"project\":\"fengshen\",\"action\":\"$1\"$ti,\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$(nonce)\"}}"
}

say "3.10 激活 → verify"
MH="smoke-machine-A"
r=$(curl -s "$BASE/" -d "$(env_json activate)"); assert "$r" OK
PKEY=$(echo "$r" | jget "d['param_key']")
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" OK

say "4.8 verify-task band=false → 解包核色带置零"
N1=$(nonce)
r=$(curl -s "$BASE/" -d "{\"project\":\"fengshen\",\"action\":\"verify-task\",\"task_info\":{\"band\":false,\"target\":100},\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$N1\"}}")
assert "$r" OK
VER=$(echo "$r" | jget "d['param_version']")
echo "$r" | jget "json.dumps(d['param_pack'])" | go run ./cmd/unpack "$PKEY" "$KEY" "$N1" "$VER" | python -c "
import sys, json
d = json.load(sys.stdin)
assert d['concat']['target_length'] == 3600, d
assert d['params']['bar_alpha']  == {'min':0,'max':0}, d
assert d['params']['bar_height'] == {'min':0,'max':0}, d
assert d['params']['noise']['max'] == 3, d
print('   band=false 色带已置零,其余透传')
"

say "4.8 verify-task band=true → 色带保留"
N2=$(nonce)
r=$(curl -s "$BASE/" -d "{\"project\":\"fengshen\",\"action\":\"verify-task\",\"task_info\":{\"band\":true,\"target\":100},\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$N2\"}}")
assert "$r" OK
VER=$(echo "$r" | jget "d['param_version']")
echo "$r" | jget "json.dumps(d['param_pack'])" | go run ./cmd/unpack "$PKEY" "$KEY" "$N2" "$VER" | grep -q '"max":60' \
  && echo "   band=true bar_alpha.max=60 保留" || fail "band=true 色带未保留"

say "4.8 task_info 缺 band → TASK_INFO_INVALID"
r=$(curl -s "$BASE/" -d "{\"project\":\"fengshen\",\"action\":\"verify-task\",\"task_info\":{\"target\":100},\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$(nonce)\"}}")
assert "$r" TASK_INFO_INVALID

say "3.10 解绑 → 他机重激活 → 封 → verify 拒 → 解封 → verify 通"
r=$(curl -s -X POST -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/cards/$KEY/unbind" -d '{"project":"fengshen","reason":"换机"}')
assert "$r" OK
MH="smoke-machine-B"
r=$(curl -s "$BASE/" -d "$(env_json activate)"); assert "$r" OK
r=$(curl -s -X POST -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/cards/$KEY/ban" -d '{"project":"fengshen","reason":"滥用"}')
assert "$r" OK
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" CARD_BANNED
r=$(curl -s -X POST -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/cards/$KEY/unban" -d '{"project":"fengshen","reason":"误封"}')
assert "$r" OK
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" OK

say "5.4 审计链"
r=$(curl -s -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/audit?project=fengshen&card_key=$KEY")
assert "$r" OK
for a in activate unbind ban unban; do echo "$r" | grep -q "$a" || fail "审计缺 $a: $r"; done
echo "   审计含 activate/unbind/ban/unban"

say "全部通过"
