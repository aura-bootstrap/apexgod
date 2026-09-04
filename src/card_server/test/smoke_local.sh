#!/usr/bin/env bash
# cardserver 本地冒烟:devlocal + DynamoDB Local 全链。
#   两级管理员:root 登录→建 admin→角色闸(403);admin 登录→业务全路由。
#   乐观锁:params base_version 冲突(CONFLICT);账号 version 冲突(CONFLICT)。
#   留痕到人:审计 actor=真实用户名。改密/禁用即时令旧会话失效(401)。
#   客户端:activate/verify/verify-task(band 两档解包核对)+ 解绑重激活 + 封/解封。
# 前置:docker run -d --name ddb-local-cardkey -p 8000:8000 amazon/dynamodb-local
set -euo pipefail
cd "$(dirname "$0")/.."

export DDB_ENDPOINT=${DDB_ENDPOINT:-http://127.0.0.1:8000}
# 会话签名密钥与主密钥:32 字节原文或 base64(见 DecodeKey)。本地固定值即可。
export SESSION_KEY=${SESSION_KEY:-smoke-session-key-0123456789abcd}
export MASTER_KEY=${MASTER_KEY:-0123456789abcdef0123456789abcdef}
# root 初始密码(EnsureRoot 幂等种入;重复运行不覆盖,故须与首跑一致)。
export ADMIN_ROOT_PASSWORD=${ADMIN_ROOT_PASSWORD:-Smoke-Root-123}
BASE="http://127.0.0.1:18090"
ADMIN_PW="Smoke-Admin-123"
ADMIN_PW2="Smoke-Admin-456"

say()  { echo; echo "== $*"; }
jget() { python -c "import sys,json; d=json.load(sys.stdin); print(eval(sys.argv[1]))" "$1"; }
fail() { echo "!! $*" >&2; exit 1; }
# assert <响应> <预期:"OK" 或错误码>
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
# login <user> <pass> → 打印整段响应
login() { curl -s -X POST "$BASE/admin/login" -d "{\"username\":\"$1\",\"password\":\"$2\"}"; }
# tokof <响应> → 取会话令牌
tokof() { echo "$1" | jget "json.loads(d['message'])['token']"; }

say "建表(幂等,含 dynamo_fengshen_admin_user)"
go run ./cmd/mktables

say "起 devlocal(EnsureRoot 种入 root)"
BIN="$(mktemp -u --suffix=.exe)"
go build -o "$BIN" ./cmd/devlocal
"$BIN" & SRV=$!
trap 'kill $SRV 2>/dev/null || true; rm -f "$BIN"' EXIT

# 就绪判据:root 能登录(EnsureRoot 在 ListenAndServe 前同步完成)
R=""
for i in $(seq 1 40); do
  R="$(login root "$ADMIN_ROOT_PASSWORD" 2>/dev/null || true)"
  if [ -n "$R" ] && echo "$R" | jget "d['ok']" 2>/dev/null | grep -q True; then break; fi
  sleep 0.3
done
assert "$R" OK
ROOT_TOKEN="$(tokof "$R")"
[ "$(echo "$R" | jget "json.loads(d['message'])['role']")" = root ] || fail "root 角色异常: $R"
AUTH_ROOT="Authorization: Bearer $ROOT_TOKEN"
echo "   root 登录 OK(role=root)"

say "角色闸:root 碰业务 → FORBIDDEN(403)"
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/cards?project=fengshen");  assert "$r" FORBIDDEN
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/params?project=fengshen"); assert "$r" FORBIDDEN
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/projects");                assert "$r" FORBIDDEN

say "root 建 admin 账号 + 列表"
ADMIN_USER="smk-$(date +%s)"
r=$(curl -s -X POST -H "$AUTH_ROOT" "$BASE/admin/users" \
  -d "{\"username\":\"$ADMIN_USER\",\"new_password\":\"$ADMIN_PW\"}"); assert "$r" OK
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/users"); assert "$r" OK
# message 是转义后的 JSON 串,用 python 解出用户名清单再断言(grep 转义引号不可靠)
UNAMES=$(echo "$r" | python -c "import sys,json;d=json.load(sys.stdin);print(' '.join(u['username'] for u in json.loads(d['message'])))")
echo "   账号清单: $UNAMES"
echo "$UNAMES" | grep -qw root || fail "用户列表缺 root: $r"
echo "$UNAMES" | grep -qw "$ADMIN_USER" || fail "用户列表缺新号: $r"
# pass_hash 永不下发(json:"-");pass_epoch 可见但不含 pass_hash
echo "$r" | grep -q pass_hash && fail "用户列表泄漏 pass_hash: $r" || true
echo "   列表含 root 与 $ADMIN_USER(无 pass_hash)"

say "root 建号查重:同名再建 → CONFLICT"
r=$(curl -s -X POST -H "$AUTH_ROOT" "$BASE/admin/users" \
  -d "{\"username\":\"$ADMIN_USER\",\"new_password\":\"$ADMIN_PW\"}"); assert "$r" CONFLICT

say "admin 登录"
r=$(login "$ADMIN_USER" "$ADMIN_PW"); assert "$r" OK
ADMIN_TOKEN="$(tokof "$r")"
[ "$(echo "$r" | jget "json.loads(d['message'])['role']")" = admin ] || fail "admin 角色异常: $r"
AUTH_ADMIN="Authorization: Bearer $ADMIN_TOKEN"
echo "   admin 登录 OK(role=admin,user=$ADMIN_USER)"

say "角色闸:admin 碰账号管理 → FORBIDDEN(403)"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/users"); assert "$r" FORBIDDEN
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/users" \
  -d '{"username":"hacker01","new_password":"whatever123"}'); assert "$r" FORBIDDEN

say "admin 业务:me / projects / generate / list / get / 原因必填"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/me"); assert "$r" OK
echo "$r" | grep -q "$ADMIN_USER" || fail "me 非当前用户: $r"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/projects"); assert "$r" OK
echo "$r" | grep -q fengshen || fail "projects 缺 fengshen: $r"
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/generate" \
  -d '{"project":"fengshen","count":2,"batch":"smoke","valid_days":30,"note":"冒烟"}'); assert "$r" OK
KEY=$(echo "$r" | jget "d['message'].split('\n')[0]")
echo "   卡密 $KEY"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/cards?project=fengshen&batch=smoke"); assert "$r" OK
echo "$r" | grep -q "$KEY" || fail "列表缺卡: $r"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/cards/$KEY?project=fengshen"); assert "$r" OK
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/$KEY/ban" -d '{"project":"fengshen"}')
assert "$r" BAD_REQUEST; echo "   原因必填生效"

say "参数乐观锁:base 对齐写成功;陈旧 base → CONFLICT"
PAYLOAD='{"concat":{"target_length":3600},"clip":{"min_sec":1},"params":{"bar_alpha":{"min":30,"max":60},"bar_height":{"min":2,"max":5},"noise":{"min":1,"max":3}}}'
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params?project=fengshen")
if echo "$r" | jget "d['ok']" | grep -q True; then V=$(echo "$r" | jget "d['param_version']"); else V=0; fi
echo "   当前版本 V=$V"
r=$(curl -s -X PUT -H "$AUTH_ADMIN" "$BASE/admin/params" \
  -d "{\"project\":\"fengshen\",\"payload\":$PAYLOAD,\"base_version\":$V}"); assert "$r" OK
VA=$(echo "$r" | jget "d['param_version']"); echo "   写入 → 版本 $VA"
r=$(curl -s -X PUT -H "$AUTH_ADMIN" "$BASE/admin/params" \
  -d "{\"project\":\"fengshen\",\"payload\":$PAYLOAD,\"base_version\":$VA}"); assert "$r" OK
VB=$(echo "$r" | jget "d['param_version']"); echo "   再写入 → 版本 $VB"
# 陈旧 base=VA(当前 VB,VA≥1)→ CONFLICT,不写
r=$(curl -s -X PUT -H "$AUTH_ADMIN" "$BASE/admin/params" \
  -d "{\"project\":\"fengshen\",\"payload\":$PAYLOAD,\"base_version\":$VA}"); assert "$r" CONFLICT
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params?project=fengshen"); assert "$r" OK
[ "$(echo "$r" | jget "d['param_version']")" = "$VB" ] || fail "冲突写竟改动了版本: $r"
echo "$r" | grep -q target_length || fail "参数读回异常: $r"
echo "   冲突未覆盖,版本仍为 $VB"

env_json() { # env_json <action> [task_info]
  local ti=""; [ $# -ge 2 ] && ti=",\"task_info\":$2"
  echo "{\"project\":\"fengshen\",\"action\":\"$1\"$ti,\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$(nonce)\"}}"
}
TS=$(date +%s); N=0
nonce() { N=$((N+1)); echo "smoke-$N-$RANDOM"; }

say "激活 → verify"
MH="smoke-machine-A"
r=$(curl -s "$BASE/" -d "$(env_json activate)"); assert "$r" OK
PKEY=$(echo "$r" | jget "d['param_key']")
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" OK

say "verify-task band=false → 解包核色带置零"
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

say "verify-task band=true → 色带保留"
N2=$(nonce)
r=$(curl -s "$BASE/" -d "{\"project\":\"fengshen\",\"action\":\"verify-task\",\"task_info\":{\"band\":true,\"target\":100},\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$N2\"}}")
assert "$r" OK
VER=$(echo "$r" | jget "d['param_version']")
echo "$r" | jget "json.dumps(d['param_pack'])" | go run ./cmd/unpack "$PKEY" "$KEY" "$N2" "$VER" | grep -q '"max":60' \
  && echo "   band=true bar_alpha.max=60 保留" || fail "band=true 色带未保留"

say "task_info 缺 band → TASK_INFO_INVALID"
r=$(curl -s "$BASE/" -d "{\"project\":\"fengshen\",\"action\":\"verify-task\",\"task_info\":{\"target\":100},\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$(nonce)\"}}")
assert "$r" TASK_INFO_INVALID

say "解绑 → 他机重激活 → 封 → verify 拒 → 解封 → verify 通"
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/$KEY/unbind" -d '{"project":"fengshen","reason":"换机"}'); assert "$r" OK
MH="smoke-machine-B"
r=$(curl -s "$BASE/" -d "$(env_json activate)"); assert "$r" OK
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/$KEY/ban" -d '{"project":"fengshen","reason":"滥用"}'); assert "$r" OK
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" CARD_BANNED
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/$KEY/unban" -d '{"project":"fengshen","reason":"误封"}'); assert "$r" OK
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" OK

say "审计链:含各动作 + actor=真实用户名(留痕到人)"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/audit?project=fengshen&card_key=$KEY"); assert "$r" OK
for a in activate unbind ban unban; do echo "$r" | grep -q "$a" || fail "审计缺 $a: $r"; done
echo "$r" | grep -q "$ADMIN_USER" || fail "审计 actor 未记真实用户名: $r"
echo "   审计含 activate/unbind/ban/unban 且 actor=$ADMIN_USER"

say "改自己密码 → 旧会话即时失效(401)+ 新密码可登录"
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/password" \
  -d "{\"current_password\":\"$ADMIN_PW\",\"new_password\":\"$ADMIN_PW2\"}"); assert "$r" OK
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/projects"); assert "$r" UNAUTHORIZED
r=$(login "$ADMIN_USER" "$ADMIN_PW2"); assert "$r" OK
AUTH_ADMIN2="Authorization: Bearer $(tokof "$r")"
r=$(curl -s -H "$AUTH_ADMIN2" "$BASE/admin/projects"); assert "$r" OK
echo "   改密后旧 token 失效、新密码登录正常"

say "root 禁用 admin → 其会话即时失效;账号乐观锁;启用后恢复"
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/users"); assert "$r" OK
AVER=$(echo "$r" | python -c "import sys,json;d=json.load(sys.stdin);us=json.loads(d['message']);print([u['version'] for u in us if u['username']=='$ADMIN_USER'][0])")
echo "   admin version=$AVER"
r=$(curl -s -X POST -H "$AUTH_ROOT" "$BASE/admin/users/$ADMIN_USER/status" \
  -d "{\"status\":\"disabled\",\"version\":$AVER}"); assert "$r" OK
r=$(curl -s -H "$AUTH_ADMIN2" "$BASE/admin/projects"); assert "$r" UNAUTHORIZED
# 陈旧 version 再操作 → CONFLICT(禁用已 bump 版本)
r=$(curl -s -X POST -H "$AUTH_ROOT" "$BASE/admin/users/$ADMIN_USER/status" \
  -d "{\"status\":\"active\",\"version\":$AVER}"); assert "$r" CONFLICT
# 新 version 启用
r=$(curl -s -X POST -H "$AUTH_ROOT" "$BASE/admin/users/$ADMIN_USER/status" \
  -d "{\"status\":\"active\",\"version\":$((AVER+1))}"); assert "$r" OK
r=$(login "$ADMIN_USER" "$ADMIN_PW2"); assert "$r" OK
echo "   禁用/启用 + 账号乐观锁 CONFLICT 生效"

say "root 不能禁用自身"
r=$(curl -s -X POST -H "$AUTH_ROOT" "$BASE/admin/users/root/status" \
  -d '{"status":"disabled","version":1}'); assert "$r" BAD_REQUEST

say "全部通过(两级管理员 + 角色闸 + 乐观锁 + 留痕到人 + 客户端全链)"
