#!/usr/bin/env bash
# billingserver 本地冒烟:devlocal + DynamoDB Local 全链。
#   两级管理员:root 登录→建 admin→角色闸(403);admin 登录→业务全路由。
#   乐观锁:params base_version 冲突(CONFLICT);账号 version 冲突(CONFLICT)。
#   留痕到人:审计 actor=真实用户名。改密/禁用即时令旧会话失效(401)。
#   删号:root delete 路由全链(自删拒/越权拒/版本冲突)+ 删后会话 401,顺带清场冒烟账号。
#   客户端:activate/verify/verify-task(band 两档解包核对)+ 同机 proof 重激活 + 解绑重激活 + 封/解封。
#   配置版本锁定:锁定当前配置成只读快照 → 老客户端(不上报版本按 0.0.0)拿旧 schema、
#   新客户端拿最新配置;解锁后即时回落。
#   加固:64 位 hex 机器码闸;方法闸;按卡参数水印(区间收窄);游标翻页 URL 安全。
# 前置:docker run -d --name ddb-local-cardkey -p 8000:8000 amazon/dynamodb-local
set -euo pipefail
cd "$(dirname "$0")/.."

# 选库只认这一个开关;test profile 默认 http://127.0.0.1:8000,
# 换端口用 FENGSHEN_SLICER_DDB_ENDPOINT_URL 覆盖。
export FENGSHEN_SLICER_RUNTIME=test
export PYTHONUTF8=1
# 三密钥(会话签名/主密钥/root 初始密码)取自内嵌 test profile,不再走环境变量。
# 沙盒要沿用既有 root 口令时设 FENGSHEN_SLICER_SECRETS_ROOTPASSWORD,本脚本登录用同一值;
# 重复运行不覆盖已存在的 root(EnsureRoot 幂等),故须与首跑一致。
ROOT_PW="${FENGSHEN_SLICER_SECRETS_ROOTPASSWORD:-qweasdzx}"
# 端口可覆盖:本脚本自起 devlocal 并写库,验证时须能避开正在跑的沙盒实例。
BASE="${CARDKEY_BASE_URL:-http://127.0.0.1:18090}"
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
# 管理端 IP 限频是固定 60 秒窗口 60 次(admin.go),本脚本 admin 调用共 67 处。
# 冷构建整跑 >60s 自然跨窗;热构建 <60s 会全落一窗,尾部被 RATE_LIMITED 打断。
# 在后半段前对齐到下一个窗口边界,把调用劈成两窗——不放宽生产闸门。
fresh_admin_window() {
  local wait=$((60 - $(date +%s) % 60 + 1))
  echo "   对齐管理端限频新窗口(等待 ${wait}s)"
  sleep "$wait"
}

say "建表(幂等,含 dynamo_fengshen_admin_user)"
go run ./cmd/mktables

say "回填并验证授权码查询索引"
go run ./cmd/backfillcardindex --apply

say "起 devlocal(EnsureRoot 种入 root)"
BIN="$(mktemp -u --suffix=.exe)"
go build -o "$BIN" ./cmd/devlocal
"$BIN" & SRV=$!
trap 'kill $SRV 2>/dev/null || true; rm -f "$BIN"' EXIT

# 就绪判据:root 能登录(EnsureRoot 在 ListenAndServe 前同步完成)
R=""
for i in $(seq 1 40); do
  R="$(login root "$ROOT_PW" 2>/dev/null || true)"
  if [ -n "$R" ] && echo "$R" | jget "d['ok']" 2>/dev/null | grep -q True; then break; fi
  sleep 0.3
done
assert "$R" OK
ROOT_TOKEN="$(tokof "$R")"
[ "$(echo "$R" | jget "json.loads(d['message'])['role']")" = root ] || fail "root 角色异常: $R"
AUTH_ROOT="Authorization: Bearer $ROOT_TOKEN"
echo "   root 登录 OK(role=root)"

say "角色闸:root 拥有所有功能管理权,碰业务 → OK(cards 空列表/params 或 NO_PARAMS)"
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/cards");  assert "$r" OK
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/params")
echo "$r" | grep -q '"ok":true\|NO_PARAMS' || fail "root 读参数应 OK 或 NO_PARAMS: $r"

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

say "admin 业务:me / generate / list / get / 原因必填"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/me"); assert "$r" OK
echo "$r" | grep -q "$ADMIN_USER" || fail "me 非当前用户: $r"
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/generate" \
  -d '{"count":2,"batch":"smoke","valid_days":30,"note":"冒烟"}'); assert "$r" OK
KEY=$(echo "$r" | jget "d['message'].split('\n')[0]")
echo "   授权码 $KEY"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/cards?batch=smoke"); assert "$r" OK
echo "$r" | grep -q "$KEY" || fail "列表缺卡: $r"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/cards/$KEY"); assert "$r" OK
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/$KEY/ban" -d '{}')
assert "$r" BAD_REQUEST; echo "   原因必填生效"

say "批次自动累加:缺 batch → 服务端分配数字批次,next 递增"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/cards/next"); assert "$r" OK
NEXT=$(echo "$r" | jget "json.loads(d['message'])['next']")
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/generate" \
  -d '{"count":1,"valid_days":1,"note":"自动批次冒烟"}'); assert "$r" OK
AKEY=$(echo "$r" | jget "d['message'].split('\n')[0]")
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/cards/$AKEY"); assert "$r" OK
ABATCH=$(echo "$r" | jget "json.loads(d['message'])['batch']")
[ "$ABATCH" = "$NEXT" ] || fail "自动批次应为 $NEXT,实际 $ABATCH: $r"
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/$AKEY/ban" -d '{"reason":"冒烟清理"}'); assert "$r" OK
echo "   自动批次 $NEXT 分配+清理 OK"

say "方法闸:方法不符 BAD_REQUEST"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/cards/generate"); assert "$r" BAD_REQUEST
echo "   方法闸生效"

say "游标翻页:limit=1 → next_cursor(URL 编码回传)→ 两页各一张且不重复"
# gsi2(按 batch)无排序键,不假设哪张在前:取第 1 页实发授权码,第 2 页只断言与之不同
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/cards?batch=smoke&limit=1"); assert "$r" OK
P1=$(echo "$r" | python -c "import sys,json;d=json.load(sys.stdin);m=json.loads(d['message']);print(m['cards'][0]['pk'])")
CUR=$(echo "$r" | python -c "import sys,json;d=json.load(sys.stdin);print(json.loads(d['message'])['next_cursor'])")
[ -n "$P1" ] || fail "第 1 页无卡: $r"
[ -n "$CUR" ] || fail "缺 next_cursor: $r"
ENC=$(python -c "import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1],safe=''))" "$CUR")
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/cards?batch=smoke&limit=1&cursor=$ENC"); assert "$r" OK
P2=$(echo "$r" | python -c "import sys,json;d=json.load(sys.stdin);m=json.loads(d['message']);print(m['cards'][0]['pk'] if m['cards'] else '')")
[ -n "$P2" ] || fail "第 2 页无卡: $r"
[ "$P1" != "$P2" ] || fail "第 2 页与第 1 页重复: $P1"
echo "   翻页 OK($P1 / $P2 互不重复,游标经 URL 编码往返)"

say "参数乐观锁:base 对齐写成功;陈旧 base → CONFLICT"
# payload 取服务端内置默认表(八域齐全、与 schema 同源)。原先引用的
# ../../fengshen-config-v2.example.json 已不在仓内,脚本从此处起整段不可达。
PAYLOAD=$(python -c "import json,sys;d=json.load(open(sys.argv[1],encoding='utf-8'));d['master']['assembly']['target_duration_sec']=3600;print(json.dumps(d,separators=(',',':'),ensure_ascii=False))" internal/core/params_defaults.json)
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params")
if echo "$r" | jget "d['ok']" | grep -q True; then V=$(echo "$r" | jget "d['param_version']"); else V=0; fi
echo "   当前版本 V=$V"
r=$(curl -s -X PUT -H "$AUTH_ADMIN" "$BASE/admin/params" \
  -d "{\"payload\":$PAYLOAD,\"base_version\":$V}"); assert "$r" OK
VA=$(echo "$r" | jget "d['param_version']"); echo "   写入 → 版本 $VA"
r=$(curl -s -X PUT -H "$AUTH_ADMIN" "$BASE/admin/params" \
  -d "{\"payload\":$PAYLOAD,\"base_version\":$VA}"); assert "$r" OK
VB=$(echo "$r" | jget "d['param_version']"); echo "   再写入 → 版本 $VB"
# 陈旧 base=VA(当前 VB,VA≥1)→ CONFLICT,不写
r=$(curl -s -X PUT -H "$AUTH_ADMIN" "$BASE/admin/params" \
  -d "{\"payload\":$PAYLOAD,\"base_version\":$VA}"); assert "$r" CONFLICT
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params"); assert "$r" OK
[ "$(echo "$r" | jget "d['param_version']")" = "$VB" ] || fail "冲突写竟改动了版本: $r"
echo "$r" | grep -q target_duration_sec || fail "参数读回异常: $r"
echo "   冲突未覆盖,版本仍为 $VB"

env_json() { # env_json <action> [task_info]
  local ti=""; [ $# -ge 2 ] && ti=",\"task_info\":$2"
  echo "{\"action\":\"$1\"$ti,\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$(nonce)\"}}"
}
TS=$(date +%s); N=0
nonce() { N=$((N+1)); echo "smoke-$N-$RANDOM"; }

say "激活 → verify(机器码须 64 位 hex)"
MH=$(printf 'A%.0s' $(seq 1 64))
r=$(curl -s "$BASE/" -d "$(env_json activate)"); assert "$r" OK
PKEY=$(echo "$r" | jget "d['param_key']")
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" OK

say "机器码闸:占位串/短串 → BAD_REQUEST"
BADMH="shared01"
r=$(curl -s "$BASE/" -d "{\"action\":\"verify\",\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$BADMH\",\"ts\":$(date +%s),\"nonce\":\"$(nonce)\"}}")
assert "$r" BAD_REQUEST

say "同机重激活:无 proof → CARD_BOUND_OTHER(且不轮换,旧 key 仍可用)"
r=$(curl -s "$BASE/" -d "$(env_json activate)"); assert "$r" CARD_BOUND_OTHER
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" OK
echo "   无 proof 拒绝且未轮换"

say "同机重激活:proof → OK + 封装回传(param_key_wrapped)→ 解封得新 key"
TS2=$(date +%s); N2=$(nonce)
PROOF=$(go run ./cmd/keytool proof "$PKEY" "$KEY" "$MH" "$TS2" "$N2")
r=$(curl -s "$BASE/" -d "{\"action\":\"activate\",\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS2,\"nonce\":\"$N2\",\"proof\":\"$PROOF\"}}")
assert "$r" OK
[ "$(echo "$r" | jget "d.get('param_key_wrapped', False)")" = "True" ] || fail "应 param_key_wrapped=true: $r"
WRAPPED=$(echo "$r" | jget "d['param_key']")
PKEY=$(go run ./cmd/keytool unwrap "$PKEY" "$WRAPPED" "$KEY" "$N2")
echo "   proof 通过,新 key 已解封(后续解包均用新 key)"

say "verify-task band=false → 解包核色带置零"
N1=$(nonce)
r=$(curl -s "$BASE/" -d "{\"action\":\"verify-task\",\"task_info\":{\"band\":false,\"target\":100},\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$N1\"}}")
assert "$r" OK
VER=$(echo "$r" | jget "d['param_version']")
echo "$r" | jget "json.dumps(d['param_pack'])" | go run ./cmd/unpack "$PKEY" "$KEY" "$N1" "$VER" | python -c "
import sys, json
d = json.load(sys.stdin)
assert d['master']['assembly']['target_duration_sec'] == 3600, d
o = d['overlay']
assert o['top_band']['enabled'] is False and o['bottom_band']['enabled'] is False, o
for k in ('title','scrolling_text'):
    assert o[k]['top_enabled'] is False and o[k]['bottom_enabled'] is False, (k, o[k])
n = d['dedup']['noise_disturbance']['strength']
assert 1 <= n['min'] < n['max'] <= 3, d
print('   band=false 叠加层全关闭,其余参数水印收窄(在配置区间内)')
"

say "verify-task band=true → 色带保留且区间不越界"
N3=$(nonce)
r=$(curl -s "$BASE/" -d "{\"action\":\"verify-task\",\"task_info\":{\"band\":true,\"target\":100},\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$N3\"}}")
assert "$r" OK
VER=$(echo "$r" | jget "d['param_version']")
echo "$r" | jget "json.dumps(d['param_pack'])" | go run ./cmd/unpack "$PKEY" "$KEY" "$N3" "$VER" | python -c "
import sys, json
d = json.load(sys.stdin)
top = d['overlay']['top_band']
ba = top['opacity']
assert top['enabled'] is True, top
assert 0.05 <= ba['min'] < ba['max'] <= 0.12, ba
print('   band=true 色带保留,透明度区间', ba)
"

say "task_info 缺 band → TASK_INFO_INVALID"
r=$(curl -s "$BASE/" -d "{\"action\":\"verify-task\",\"task_info\":{\"target\":100},\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$(nonce)\"}}")
assert "$r" TASK_INFO_INVALID

fresh_admin_window
say "配置版本锁定:锁指定历史版本 → 老客户端拿快照,新客户端拿最新"
CV=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params" | jget "d['param_version']")
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/params/locks" \
  -d "{\"version\":$CV,\"max_client_version\":\"2.12.16\"}"); assert "$r" OK
LOCK_ID=$(echo "$r" | jget "json.loads(d['message'])['id']")
LOCK_VER=$(echo "$r" | jget "d['param_version']")
echo "   已锁定:id=$LOCK_ID 快照自 v$LOCK_VER"
# 规则:被锁版本不得小于等于已锁定的版本(同版本再锁/锁更老的都拒);来源不存在拒;阈值非法拒
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/params/locks" \
  -d "{\"version\":$CV,\"max_client_version\":\"2.13.0\"}"); assert "$r" BAD_REQUEST
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/params/locks" \
  -d '{"version":1,"max_client_version":"2.13.0"}'); assert "$r" BAD_REQUEST
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/params/locks" \
  -d '{"version":99,"max_client_version":"2.13.0"}'); assert "$r" BAD_REQUEST
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/params/locks" \
  -d "{\"version\":$CV,\"max_client_version\":\"abc\"}"); assert "$r" BAD_REQUEST
# 列表 + 只读详情(带快照 payload)+ 不存在的 ID
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params/locks"); assert "$r" OK
LOCK_MAX=$(echo "$r" | jget "json.loads(d['message'])[0]['max_client_version']")
[ "$LOCK_MAX" = "2.12.16" ] || fail "锁定线列表异常: $r"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params/locks/$LOCK_ID"); assert "$r" OK
echo "$r" | grep -q target_duration_sec || fail "锁定线详情应含快照 payload: $r"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params/locks/999"); assert "$r" BAD_REQUEST

# 当前配置换成可区分的新七域版本,验证锁定快照不随当前线变化
NEWP=$(python -c "import json,sys;d=json.loads(sys.argv[1]);d['master']['assembly']['target_duration_sec']=4200;print(json.dumps(d,separators=(',',':'),ensure_ascii=False))" "$PAYLOAD")
r=$(curl -s -X PUT -H "$AUTH_ADMIN" "$BASE/admin/params" \
  -d "{\"payload\":$NEWP,\"base_version\":$CV}"); assert "$r" OK
NEWVER=$(echo "$r" | jget "d['param_version']")
echo "   最新配置 → v$NEWVER(新 schema,已无旧键)"
# 阈值重复 → CONFLICT(来源版本合法,阈值撞车;写法不同但规范化后相同也算重复)
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/params/locks" \
  -d "{\"version\":$NEWVER,\"max_client_version\":\"2.012.16\"}"); assert "$r" CONFLICT

# 按客户端版本路由:无 ver(存量老客户端)→ 锁定快照
vt() { # vt <nonce> <task_info-json>
  curl -s "$BASE/" -d "{\"action\":\"verify-task\",\"task_info\":$2,\"auth\":{\"card_key\":\"$KEY\",\"machine_hash\":\"$MH\",\"ts\":$TS,\"nonce\":\"$1\"}}"
}
N4=$(nonce); r=$(vt "$N4" '{"band":true,"target":100}'); assert "$r" OK
[ "$(echo "$r" | jget "d['param_version']")" = "$LOCK_VER" ] || fail "无 ver 应命中锁定线 v$LOCK_VER: $r"
echo "$r" | jget "json.dumps(d['param_pack'])" | go run ./cmd/unpack "$PKEY" "$KEY" "$N4" "$LOCK_VER" | python -c "
import sys, json
d = json.load(sys.stdin)
assert d['master']['assembly']['target_duration_sec'] == 3600, d
print('   老客户端(无 ver)拿到锁定快照 target_duration_sec=3600')
"
# ver=阈值本身(闭区间)→ 仍是锁定快照
N5=$(nonce); r=$(vt "$N5" '{"band":true,"target":100,"ver":"2.12.16"}'); assert "$r" OK
[ "$(echo "$r" | jget "d['param_version']")" = "$LOCK_VER" ] || fail "ver=2.12.16 应命中锁定线: $r"
# ver 越过阈值 → 最新配置(新 schema)
N6=$(nonce); r=$(vt "$N6" '{"band":true,"target":100,"ver":"2.13.16"}'); assert "$r" OK
[ "$(echo "$r" | jget "d['param_version']")" = "$NEWVER" ] || fail "ver=2.13.16 应拿最新配置 v$NEWVER: $r"
echo "$r" | jget "json.dumps(d['param_pack'])" | go run ./cmd/unpack "$PKEY" "$KEY" "$N6" "$NEWVER" | python -c "
import sys, json
d = json.load(sys.stdin)
assert d['master']['assembly']['target_duration_sec'] == 4200, d
print('   新客户端拿到最新配置 target_duration_sec=4200')
"

say "锁定线冻结 highlight 域:当前线改 schema 后旧客户端仍取快照"
# 「模型中心唯一入口」属断代删除:删 highlight.scoring 五字段与 stem_separation.device。
# 本段形状无关——先记下锁定快照的 highlight 域与 device 存在性,再改当前线 highlight,
# 断言旧客户端解包结果与快照逐字节一致、且确实不同于新当前线。删字段前后都成立,
# 不会像「断言新 schema 无 scoring」那样在删除前先红一次。
SNAP=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params/locks/$LOCK_ID" \
  | jget "json.dumps(json.loads(d['message'])['payload'],sort_keys=True,separators=(',',':'),ensure_ascii=False)")
NEWHL=$(python -c "
import json,sys
d=json.loads(sys.argv[1])
hl=d['highlight']
(hl['quality'] if 'quality' in hl else hl['analysis'])['min_highlight_score']=0.42
print(json.dumps(d,separators=(',',':'),ensure_ascii=False))
" "$NEWP")
r=$(curl -s -X PUT -H "$AUTH_ADMIN" "$BASE/admin/params" \
  -d "{\"payload\":$NEWHL,\"base_version\":$NEWVER}"); assert "$r" OK
HLVER=$(echo "$r" | jget "d['param_version']")
N8=$(nonce); r=$(vt "$N8" '{"band":true,"target":100,"ver":"2.12.16"}'); assert "$r" OK
[ "$(echo "$r" | jget "d['param_version']")" = "$LOCK_VER" ] || fail "改当前线后 ver=2.12.16 仍应命中锁定线 v$LOCK_VER: $r"
echo "$r" | jget "json.dumps(d['param_pack'])" | go run ./cmd/unpack "$PKEY" "$KEY" "$N8" "$LOCK_VER" | python -c "
import sys, json
got = json.load(sys.stdin)
snap = json.loads(sys.argv[1])
submitted = json.loads(sys.argv[2])
canon = lambda o: json.dumps(o, sort_keys=True, separators=(',',':'), ensure_ascii=False)
assert canon(got['highlight']) == canon(snap['highlight']), 'highlight 域被当前线污染'
assert canon(got['highlight']) != canon(submitted['highlight']), '当前线未真正改动,本段失去判别力'
print('   旧客户端 highlight 域与锁定快照逐字节一致(scoring 随快照冻结)')
" "$SNAP" "$NEWHL"

# device 归 dedup.audio_timbre,而 adaptParamsForClient 对 <2.13.0 的客户端整块剥掉该域,
# 故须在 >=2.13.0 的阈值上另建一条锁定线才验得到。来源取刚推进的 HLVER(严格大于已锁的
# LOCK_VER,满足服务端「来源须新于所有已锁版本」),阈值 2.14.4 与 2.12.16 不撞车。
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/params/locks" \
  -d "{\"version\":$HLVER,\"max_client_version\":\"2.14.4\"}"); assert "$r" OK
LOCK2_ID=$(echo "$r" | jget "json.loads(d['message'])['id']")
LOCK2_VER=$(echo "$r" | jget "d['param_version']")
SNAP2=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params/locks/$LOCK2_ID" \
  | jget "json.dumps(json.loads(d['message'])['payload'],sort_keys=True,separators=(',',':'),ensure_ascii=False)")
# 第二条锁定线的快照就是建线时的当前线,故须再推进一次当前线才有判别力
NEWHL2=$(python -c "
import json,sys
d=json.loads(sys.argv[1])
hl=d['highlight']
(hl['quality'] if 'quality' in hl else hl['analysis'])['min_highlight_score']=0.55
print(json.dumps(d,separators=(',',':'),ensure_ascii=False))
" "$NEWHL")
r=$(curl -s -X PUT -H "$AUTH_ADMIN" "$BASE/admin/params" \
  -d "{\"payload\":$NEWHL2,\"base_version\":$HLVER}"); assert "$r" OK
HL2VER=$(echo "$r" | jget "d['param_version']")
N9=$(nonce); r=$(vt "$N9" '{"band":true,"target":100,"ver":"2.14.4"}'); assert "$r" OK
[ "$(echo "$r" | jget "d['param_version']")" = "$LOCK2_VER" ] || fail "ver=2.14.4 应命中第二条锁定线 v$LOCK2_VER: $r"
echo "$r" | jget "json.dumps(d['param_pack'])" | go run ./cmd/unpack "$PKEY" "$KEY" "$N9" "$LOCK2_VER" | python -c "
import sys, json
got = json.load(sys.stdin)
snap = json.loads(sys.argv[1])
submitted = json.loads(sys.argv[2])
canon = lambda o: json.dumps(o, sort_keys=True, separators=(',',':'), ensure_ascii=False)
assert canon(got['highlight']) == canon(snap['highlight']), 'highlight 域被当前线污染'
assert canon(got['highlight']) != canon(submitted['highlight']), '取到的是当前线而非锁定快照'
gs = got['dedup']['audio_timbre']['stem_separation']
ss = snap['dedup']['audio_timbre']['stem_separation']
assert ('device' in gs) == ('device' in ss), 'device 存在性与快照不一致'
if 'device' in ss:
    assert gs['device'] == ss['device'], 'device 取值被改写'
print('   2.14.4 客户端 highlight 与 stem_separation.device 均取自锁定快照')
" "$SNAP2" "$NEWHL2"
# 本段自建的锁定线就地清掉,下游「解除锁定」段仍只见 LOCK_ID 一条
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/params/locks/$LOCK2_ID/delete"); assert "$r" OK
# 下游「删锁后回落最新配置」断言须对齐本次推进后的当前版本
NEWVER=$HL2VER

# ver 类型不对 → TASK_INFO_INVALID(不静默当 0.0.0)
r=$(vt "$(nonce)" '{"band":true,"target":100,"ver":212}'); assert "$r" TASK_INFO_INVALID

say "解除锁定 → 该区间客户端回落最新配置"
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/params/locks/$LOCK_ID/delete"); assert "$r" OK
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params/locks"); assert "$r" OK
[ "$(echo "$r" | jget "d['message']")" = "[]" ] || fail "删后列表应为空表: $r"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/params/locks/$LOCK_ID"); assert "$r" BAD_REQUEST
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/params/locks/$LOCK_ID/delete"); assert "$r" BAD_REQUEST
N7=$(nonce); r=$(vt "$N7" '{"band":true,"target":100}'); assert "$r" OK
[ "$(echo "$r" | jget "d['param_version']")" = "$NEWVER" ] || fail "删锁后老客户端应回落最新配置: $r"
echo "   删锁即时生效:无 ver 请求已回落到 v$NEWVER"
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/audit?card_key=__params__"); assert "$r" OK
for a in params_lock params_unlock; do echo "$r" | grep -q "$a" || fail "审计缺 $a: $r"; done
echo "   审计含 params_lock/params_unlock"

say "解绑 → 他机重激活 → 封 → verify 拒 → 解封 → verify 通"
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/$KEY/unbind" -d '{"reason":"换机"}'); assert "$r" OK
MH=$(printf 'B%.0s' $(seq 1 64))
r=$(curl -s "$BASE/" -d "$(env_json activate)"); assert "$r" OK
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/$KEY/ban" -d '{"reason":"滥用"}'); assert "$r" OK
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" CARD_BANNED
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/cards/$KEY/unban" -d '{"reason":"误封"}'); assert "$r" OK
r=$(curl -s "$BASE/" -d "$(env_json verify)"); assert "$r" OK

say "审计链:含各动作 + actor=真实用户名(留痕到人)"
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/audit?card_key=$KEY"); assert "$r" OK
for a in activate unbind ban unban; do echo "$r" | grep -q "$a" || fail "审计缺 $a: $r"; done
echo "$r" | grep -q "$ADMIN_USER" || fail "审计 actor 未记真实用户名: $r"
echo "   审计含 activate/unbind/ban/unban 且 actor=$ADMIN_USER"

say "改自己密码 → 旧会话即时失效(401)+ 新密码可登录"
r=$(curl -s -X POST -H "$AUTH_ADMIN" "$BASE/admin/password" \
  -d "{\"current_password\":\"$ADMIN_PW\",\"new_password\":\"$ADMIN_PW2\"}"); assert "$r" OK
r=$(curl -s -H "$AUTH_ADMIN" "$BASE/admin/me"); assert "$r" UNAUTHORIZED
r=$(login "$ADMIN_USER" "$ADMIN_PW2"); assert "$r" OK
AUTH_ADMIN2="Authorization: Bearer $(tokof "$r")"
r=$(curl -s -H "$AUTH_ADMIN2" "$BASE/admin/me"); assert "$r" OK
echo "   改密后旧 token 失效、新密码登录正常"

say "root 禁用 admin → 其会话即时失效;账号乐观锁;启用后恢复"
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/users"); assert "$r" OK
AVER=$(echo "$r" | python -c "import sys,json;d=json.load(sys.stdin);us=json.loads(d['message']);print([u['version'] for u in us if u['username']=='$ADMIN_USER'][0])")
echo "   admin version=$AVER"
r=$(curl -s -X POST -H "$AUTH_ROOT" "$BASE/admin/users/$ADMIN_USER/status" \
  -d "{\"status\":\"disabled\",\"version\":$AVER}"); assert "$r" OK
r=$(curl -s -H "$AUTH_ADMIN2" "$BASE/admin/me"); assert "$r" UNAUTHORIZED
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

say "root 删除 admin 账号:delete 路由全链 + 清场冒烟账号"
# root 不能删除自身
r=$(curl -s -X POST -H "$AUTH_ROOT" "$BASE/admin/users/root/delete" \
  -d '{"version":1}'); assert "$r" BAD_REQUEST
# admin 越权删账号 → FORBIDDEN(角色闸)
r=$(curl -s -X POST -H "$AUTH_ADMIN2" "$BASE/admin/users/$ADMIN_USER/delete" \
  -d '{"version":1}'); assert "$r" FORBIDDEN
# 取当前版本(前面禁用/启用已 bump 过)
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/users"); assert "$r" OK
DVER=$(echo "$r" | python -c "import sys,json;d=json.load(sys.stdin);us=json.loads(d['message']);print([u['version'] for u in us if u['username']=='$ADMIN_USER'][0])")
echo "   admin version=$DVER"
# 版本不符 → CONFLICT,不删
r=$(curl -s -X POST -H "$AUTH_ROOT" "$BASE/admin/users/$ADMIN_USER/delete" \
  -d "{\"version\":$((DVER+9))}"); assert "$r" CONFLICT
# 当前版本删除 → OK;其会话立即失效;列表不再含(冒烟账号就此清场)
r=$(curl -s -X POST -H "$AUTH_ROOT" "$BASE/admin/users/$ADMIN_USER/delete" \
  -d "{\"version\":$DVER}"); assert "$r" OK
r=$(curl -s -H "$AUTH_ADMIN2" "$BASE/admin/me"); assert "$r" UNAUTHORIZED
r=$(curl -s -H "$AUTH_ROOT" "$BASE/admin/users"); assert "$r" OK
UNAMES=$(echo "$r" | python -c "import sys,json;d=json.load(sys.stdin);print(' '.join(u['username'] for u in json.loads(d['message'])))")
echo "$UNAMES" | grep -qw "$ADMIN_USER" && fail "删除后列表仍含 $ADMIN_USER: $r" || true
echo "   删除成功:旧会话 401 + 列表清场(user_delete 审计断言见单测 TestAdminUserDeleteRoute)"

say "全部通过(两级管理员 + 角色闸 + 乐观锁 + 留痕到人 + 删号清场 + 客户端全链 + proof 重激活 + 水印 + 游标翻页 + 方法闸 + 配置版本锁定路由)"
