package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	redimo "github.com/aura-studio/redimo/v2"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// store_redimo.go 单表 redimo 存储封装层：把 JSON 序列化、键拼接、整值 CAS、过期判断全部收敛到这里。
// 上层 machine/cardkey/params/user/audit/replay/ratelimit 只调 store 的红语义方法，
// 不再直接拼 dynamodb.*Input。设计见 .kiro/specs/redimo-single-table/design.md。

// 键族前缀(keyNS 项目命名空间隔离多项目共表;各键族互不相交;卡号本体 Crockford base32
// 含 "-",不含 ":",天然不撞前缀)。
const keyNS = "fengshen-slicer:"

const (
	keyCard       = keyNS + "card:"          // fengshen-slicer:card:<KEY>  整张授权码 JSON(String+meta,可枚举)
	keyParams     = keyNS + "params:current" // 参数当前态单例 {version,payload}
	keyBatchSeq   = keyNS + "batch:seq"      // 批次计数器(N)
	keyNonce      = keyNS + "nonce:"         // nonce:<n>         meta-only,存在即已烧,TTL 7200s
	keyRate       = keyNS + "rl:"            // rl:<scope>:<id>:<win> 窗口计数(N)
	keyRateFail   = keyNS + "rl:fail:"       // rl:fail:<scope>:<id> {fails,locked_until}
	keyUser       = keyNS + "user:"          // user:<username>   整条账户 JSON(String+meta,可枚举)
	keyAudit      = keyNS + "audit:"         // audit:<pk>        审计链(List,RPUSH 追加/LRANGE 读)
	keyParamsHist = keyNS + "params:hist:"   // params:hist:<version> {version,payload,saved_at,actor}
	// 配置版本锁定(见 paramlock.go):索引单行 + 每线一行 payload。索引单独成行是为了
	// verify-task 热路径只多一次 GET,不用 scanKeys 全表扫描。
	keyParamsLockIdx = keyNS + "params:locks" // 锁定线索引 []ParamLockEntry(小 JSON,按阈值升序)
	keyParamsLock    = keyNS + "params:lock:" // params:lock:<id> 锁定线快照 {…,payload}

	// V3 旧版本化命名空间：配置域统一后只读保留,作迁移基线与存量 ConfigRef/版本锁别名,永不改写。
	// 系统配置与 provider-secret 元数据非版本化、与轨道无关,仍用原键。
	keyParamsV3         = keyNS + "params:v3:current"
	keyParamsSystemV3   = keyNS + "params:v3:system:current"
	keyParamsHistV3     = keyNS + "params:v3:hist:"
	keyParamsLockIdxV3  = keyNS + "params:v3:locks"
	keyParamsLockV3     = keyNS + "params:v3:lock:"
	keyProviderSecretV3 = keyNS + "params:v3:provider-secret:"
	auditParamsV3       = "__params__:v3"
)

// 配置域统一：V2/V3 共用 params:current/hist/locks/lock 与 __params__ 审计链。
// track 仅作视图选择器,存储键不再分轨;下列选择器保留 track 校验以拒绝非法值。
func paramsCurrentKey(track ConfigTrack) (string, error) {
	if err := validateConfigTrack(track); err != nil {
		return "", err
	}
	return keyParams, nil
}

func paramsHistKey(track ConfigTrack, version int64) (string, error) {
	if err := validateConfigTrack(track); err != nil {
		return "", err
	}
	return keyParamsHist + strconv.FormatInt(version, 10), nil
}

func paramsLockIdxKey(track ConfigTrack) (string, error) {
	if err := validateConfigTrack(track); err != nil {
		return "", err
	}
	return keyParamsLockIdx, nil
}

func paramsLockKey(track ConfigTrack, id int64) (string, error) {
	if err := validateConfigTrack(track); err != nil {
		return "", err
	}
	return keyParamsLock + strconv.FormatInt(id, 10), nil
}

func paramsAuditKey(track ConfigTrack) (string, error) {
	if err := validateConfigTrack(track); err != nil {
		return "", err
	}
	return "__params__", nil
}

// store 持有强一致 redimo.Client、原生 DynamoDB 句柄与可注入时钟。
type store struct {
	cli       redimo.Client
	ddb       *dynamodb.Client
	tableName string
	now       func() time.Time
}

// newStore 以默认属性名(pk/sk/skN)+ 强一致读装配 redimo 客户端,指向 tableName。
func newStore(ddb *dynamodb.Client, tableName string, now func() time.Time) *store {
	cli := redimo.NewClient(ddb).Table(tableName).StronglyConsistent()
	if now == nil {
		now = time.Now
	}
	return &store{cli: cli, ddb: ddb, tableName: tableName, now: now}
}

// ---- 序列化 ----

// mustMarshal 确定性 JSON 序列化(Go 结构体字段声明序固定,encoding/json 输出字节稳定,
// 这是 SETCAS 整值比较成立的前提)。仅用于内部已知合法数据,失败即 panic。
func mustMarshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic("cardkey: 存储序列化失败: " + err.Error())
	}
	return string(b)
}

// ---- 卡存储视图 ----

// cardStored 是 Card 的落库视图:param_key_enc 参与 JSON 序列化(密文随值项落库并计入
// CAS 基线);GSI 字段已随无 GSI 化删除。对外仍用 Card(param_key_enc 保持 json:"-" 不下发)。
type cardStored struct {
	PK                   string                `json:"pk"`
	Status               string                `json:"status"`
	MachineHash          string                `json:"machine_hash,omitempty"`
	DeviceID             string                `json:"device_id,omitempty"`
	DevicePublicKey      string                `json:"device_public_key,omitempty"`
	DeviceVersion        int                   `json:"device_version,omitempty"`
	HardwareFingerprints []HardwareFingerprint `json:"hardware_fingerprints,omitempty"`
	HardwareUpdatedAt    int64                 `json:"hardware_updated_at,omitempty"`
	DeviceMigratedAt     int64                 `json:"device_migrated_at,omitempty"`
	Gen                  int64                 `json:"gen"`
	ValidDays            int64                 `json:"valid_days"`
	ActivatedAt          int64                 `json:"activated_at,omitempty"`
	ExpiresAt            int64                 `json:"expires_at,omitempty"`
	Batch                string                `json:"batch"`
	Note                 string                `json:"note,omitempty"`
	CreatedAt            int64                 `json:"created_at"`
	Degraded             bool                  `json:"degraded,omitempty"`
	VMHint               bool                  `json:"vm_hint,omitempty"`
	GenerationDev        bool                  `json:"generation_dev,omitempty"`
	ParamKeyEnc          string                `json:"param_key_enc,omitempty"` // 密文落库,但响应层仍由 Card(json:"-")拦截
	VerifyCount          int64                 `json:"verify_count"`
	FirstVerifyAt        int64                 `json:"first_verify_at,omitempty"`
	LastVerifyAt         int64                 `json:"last_verify_at,omitempty"`
	UnbindCount          int64                 `json:"unbind_count"`
}

func cardToStored(c *Card) cardStored {
	return cardStored{
		PK: c.PK, Status: c.Status, MachineHash: c.MachineHash,
		DeviceID: c.DeviceID, DevicePublicKey: c.DevicePublicKey, DeviceVersion: c.DeviceVersion,
		HardwareFingerprints: c.HardwareFingerprints, HardwareUpdatedAt: c.HardwareUpdatedAt,
		DeviceMigratedAt: c.DeviceMigratedAt, Gen: c.Gen, ValidDays: c.ValidDays,
		ActivatedAt: c.ActivatedAt, ExpiresAt: c.ExpiresAt, Batch: c.Batch, Note: c.Note,
		CreatedAt: c.CreatedAt, Degraded: c.Degraded, VMHint: c.VMHint, GenerationDev: c.GenerationDev, ParamKeyEnc: c.ParamKeyEnc,
		VerifyCount: c.VerifyCount, FirstVerifyAt: c.FirstVerifyAt, LastVerifyAt: c.LastVerifyAt,
		UnbindCount: c.UnbindCount,
	}
}

func storedToCard(cs *cardStored) *Card {
	return &Card{
		PK: cs.PK, Status: cs.Status, MachineHash: cs.MachineHash,
		DeviceID: cs.DeviceID, DevicePublicKey: cs.DevicePublicKey, DeviceVersion: cs.DeviceVersion,
		HardwareFingerprints: cs.HardwareFingerprints, HardwareUpdatedAt: cs.HardwareUpdatedAt,
		DeviceMigratedAt: cs.DeviceMigratedAt, Gen: cs.Gen, ValidDays: cs.ValidDays,
		ActivatedAt: cs.ActivatedAt, ExpiresAt: cs.ExpiresAt, Batch: cs.Batch, Note: cs.Note,
		CreatedAt: cs.CreatedAt, Degraded: cs.Degraded, VMHint: cs.VMHint, GenerationDev: cs.GenerationDev, ParamKeyEnc: cs.ParamKeyEnc,
		VerifyCount: cs.VerifyCount, FirstVerifyAt: cs.FirstVerifyAt, LastVerifyAt: cs.LastVerifyAt,
		UnbindCount: cs.UnbindCount,
	}
}

// ---- 账户存储视图 ----

// userStored 是 User 的落库视图:pass_hash 参与 JSON 序列化(随值项落库并计入 CAS 基线);
// 对外仍用 User(pass_hash 保持 json:"-" 不下发)。
type userStored struct {
	Username  string `json:"username"`
	Role      string `json:"role"`
	PassHash  string `json:"pass_hash"`
	Status    string `json:"status"`
	PassEpoch int64  `json:"pass_epoch"`
	Version   int64  `json:"version"`
	CreatedAt int64  `json:"created_at"`
	CreatedBy string `json:"created_by,omitempty"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

func userToStored(u *User) userStored {
	return userStored{
		Username: u.Username, Role: u.Role, PassHash: u.PassHash, Status: u.Status,
		PassEpoch: u.PassEpoch, Version: u.Version, CreatedAt: u.CreatedAt,
		CreatedBy: u.CreatedBy, UpdatedAt: u.UpdatedAt,
	}
}

func storedToUser(us *userStored) *User {
	return &User{
		Username: us.Username, Role: us.Role, PassHash: us.PassHash, Status: us.Status,
		PassEpoch: us.PassEpoch, Version: us.Version, CreatedAt: us.CreatedAt,
		CreatedBy: us.CreatedBy, UpdatedAt: us.UpdatedAt,
	}
}

// ---- 卡族存取 ----

// getCard 读单卡;不存在返回 (nil, nil)。值项缺但 meta 在(崩溃残留)同样视为不存在。
func (st *store) getCard(ctx context.Context, key string) (*Card, error) {
	rv, err := st.cli.GET(keyCard + key)
	if err != nil {
		return nil, err
	}
	if rv.Empty() {
		return nil, nil
	}
	var cs cardStored
	if err := json.Unmarshal([]byte(rv.String()), &cs); err != nil {
		return nil, err
	}
	return storedToCard(&cs), nil
}

// createCard 新建卡:meta/value/查询索引同一事务写入;live 键碰撞返回 created=false。
func (st *store) createCard(ctx context.Context, c *Card) (bool, error) {
	return st.createCardWithIndexes(ctx, c)
}

// casCard 整值 CAS:查询索引集合变化时与主值同一事务更新;其余字段沿用轻量 SETCAS。
// 任何并发改动(含非条件字段)都会改变整值字节使陈旧写失败 → 等价/强于原 gen 多属性条件。
func (st *store) casCard(ctx context.Context, old *Card, mutate func(*Card)) (bool, error) {
	oldJSON := mustMarshal(cardToStored(old))
	next := *old
	mutate(&next)
	newJSON := mustMarshal(cardToStored(&next))
	remove, add := cardIndexDiff(old, &next)
	if len(remove) == 0 && len(add) == 0 {
		return st.cli.SETCAS(keyCard+old.PK, redimo.StringValue{S: newJSON}, redimo.StringValue{S: oldJSON}, true)
	}
	return st.casCardWithIndexes(ctx, old, &next, remove, add)
}

// ---- 字节稳定性:json.RawMessage 需统一 compact ----

// compactRaw 规范化 JSON 文本为紧凑形。json.Marshal 对 RawMessage 会做 compaction,
// 若写入值与 CAS 基线一侧 compact 一侧不 compact,SETCAS 整值比对会永远失败;
// 写入与基线两侧都经此规范化即可保证字节一致。非法输入原样返回(合法性由调用方把关)。
func compactRaw(raw json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return raw
	}
	return buf.Bytes()
}

// ---- 批次计数器 ----

// batchSeq 读批次计数器;不存在返回 (0, false)。
func (st *store) batchSeq(ctx context.Context) (int64, bool, error) {
	rv, err := st.cli.GET(keyBatchSeq)
	if err != nil {
		return 0, false, err
	}
	if rv.Empty() {
		return 0, false, nil
	}
	return rv.Int(), true, nil
}

// advanceBatchSeq 整值 CAS 推进计数器:exists=false 走 attribute_not_exists 语义,
// 否则以 cur 为基线。冲突返回 ok=false(调用方映射 SERVER_BUSY)。
func (st *store) advanceBatchSeq(ctx context.Context, cur, newSeq int64, exists bool) (bool, error) {
	return st.cli.SETCAS(keyBatchSeq, redimo.IntValue{I: newSeq}, redimo.IntValue{I: cur}, exists)
}

// ---- 参数当前态 ----

// paramsStored 参数当前态落库形态{version, payload};payload 存紧凑 JSON。
type paramsStored struct {
	Version int64           `json:"version"`
	Payload json.RawMessage `json:"payload"`
}

// getParams 按 track 读参数当前态;未配置返回 (nil, nil)。
func (st *store) getParams(ctx context.Context, track ConfigTrack) (*ParamsRow, bool, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, false, err
	}
	key, err := paramsCurrentKey(track)
	if err != nil {
		return nil, false, err
	}
	rv, err := st.cli.WithContext(ctx).GET(key)
	if err != nil {
		return nil, false, err
	}
	if rv.Empty() {
		return nil, false, nil
	}
	var ps paramsStored
	if err := json.Unmarshal([]byte(rv.String()), &ps); err != nil {
		return nil, false, err
	}
	return &ParamsRow{Version: ps.Version, Payload: ps.Payload}, true, nil
}

// casParams 按 track 写参数当前态:firstWrite 走 attribute_not_exists 语义,否则以 old 整值为基线。
// V2 paramsStored 字段顺序、compact 与 SETCAS 字节保持不变。
func (st *store) casParams(ctx context.Context, old *ParamsRow, newVersion int64, newPayload json.RawMessage, firstWrite bool, track ConfigTrack) (bool, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return false, err
	}
	key, err := paramsCurrentKey(track)
	if err != nil {
		return false, err
	}
	newJSON := mustMarshal(paramsStored{Version: newVersion, Payload: compactRaw(newPayload)})
	if firstWrite {
		return st.cli.WithContext(ctx).SETCAS(key, redimo.StringValue{S: newJSON}, nil, false)
	}
	oldJSON := mustMarshal(paramsStored{Version: old.Version, Payload: compactRaw(old.Payload)})
	return st.cli.WithContext(ctx).SETCAS(key, redimo.StringValue{S: newJSON}, redimo.StringValue{S: oldJSON}, true)
}

func (st *store) getV3SystemConfig(ctx context.Context) (json.RawMessage, bool, error) {
	rv, err := st.cli.WithContext(ctx).GET(keyParamsSystemV3)
	if err != nil {
		return nil, false, err
	}
	if rv.Empty() {
		return nil, false, nil
	}
	return json.RawMessage(rv.String()), true, nil
}

func (st *store) putV3SystemConfig(ctx context.Context, payload json.RawMessage) error {
	_, err := st.cli.WithContext(ctx).SET(keyParamsSystemV3, string(compactRaw(payload)))
	return err
}

func providerSecretKey(track ConfigTrack, provider Provider) (string, error) {
	if track != ConfigTrackV3 || !validProvider(provider) {
		return "", cerr(CodeBadRequest, "Provider 秘密状态键非法")
	}
	return keyProviderSecretV3 + string(provider), nil
}

func (st *store) getProviderSecret(ctx context.Context, track ConfigTrack, provider Provider) (*providerSecretMetadata, bool, error) {
	key, err := providerSecretKey(track, provider)
	if err != nil {
		return nil, false, err
	}
	rv, err := st.cli.WithContext(ctx).GET(key)
	if err != nil {
		return nil, false, err
	}
	if rv.Empty() {
		return nil, false, nil
	}
	var metadata providerSecretMetadata
	if err := json.Unmarshal([]byte(rv.String()), &metadata); err != nil {
		return nil, false, err
	}
	return &metadata, true, nil
}

func (st *store) casProviderSecret(ctx context.Context, old *providerSecretMetadata, next providerSecretMetadata, firstWrite bool) (bool, error) {
	key, err := providerSecretKey(next.Track, next.Provider)
	if err != nil {
		return false, err
	}
	newJSON := mustMarshal(next)
	if firstWrite {
		return st.cli.WithContext(ctx).SETCAS(key, redimo.StringValue{S: newJSON}, nil, false)
	}
	if old == nil {
		return false, errors.New("provider secret CAS baseline is required")
	}
	return st.cli.WithContext(ctx).SETCAS(key, redimo.StringValue{S: newJSON}, redimo.StringValue{S: mustMarshal(*old)}, true)
}

// ---- 参数历史 ----

// paramsHistStored 历史条目落库形态{version, payload, saved_at, actor};payload 紧凑。
type paramsHistStored struct {
	Version int64           `json:"version"`
	Payload json.RawMessage `json:"payload"`
	SavedAt int64           `json:"saved_at"`
	Actor   string          `json:"actor"`
}

// putParamsHist 按 track 写一条历史(每版本一键):建 meta + SET + 180 天 exp。
func (st *store) putParamsHist(ctx context.Context, version int64, payload json.RawMessage, actor string, now int64, track ConfigTrack) error {
	err := validateConfigTrack(track)
	if err != nil {
		return err
	}
	key, err := paramsHistKey(track, version)
	if err != nil {
		return err
	}
	if _, err := st.cli.WithContext(ctx).CreateTypeIfAbsent(key, redimo.TypeString, 0, now); err != nil {
		return err
	}
	if _, err := st.cli.WithContext(ctx).SET(key, mustMarshal(paramsHistStored{
		Version: version, Payload: compactRaw(payload), SavedAt: now, Actor: actor,
	})); err != nil {
		return err
	}
	_, err = st.cli.WithContext(ctx).SetExpire(key, now+paramsHistTTLSeconds)
	return err
}

// paramsHistRepairActor 历史行补记的执行者标记:原 actor 已随断口丢失,标记为系统补记。
const paramsHistRepairActor = "system-repair"

// ensureCurrentParamsHist 在本轨 current 历史缺失时补记;失败也返回合成条目。
func (st *store) ensureCurrentParamsHist(ctx context.Context, cur *ParamsRow, track ConfigTrack) ParamsHistoryEntry {
	now := st.now().Unix()
	if err := st.putParamsHist(ctx, cur.Version, cur.Payload, paramsHistRepairActor, now, track); err != nil {
		log.Printf("cardkey: 参数历史补记失败 version=%d: %v", cur.Version, err)
	}
	return ParamsHistoryEntry{Version: cur.Version, SavedAt: now, Actor: paramsHistRepairActor}
}

// paramsHistory 以本轨 current N 直接 BatchGET 本轨 1..N,跳过 TTL/写断口缺口,禁止 Scan 回退。
func (st *store) paramsHistory(ctx context.Context, track ConfigTrack) ([]ParamsHistoryEntry, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, err
	}
	cur, found, err := st.getParams(ctx, track)
	if err != nil {
		return nil, err
	}
	if !found {
		return []ParamsHistoryEntry{}, nil
	}
	keys := make([]string, 0, cur.Version)
	for v := cur.Version; v >= 1; v-- {
		key, keyErr := paramsHistKey(track, v)
		if keyErr != nil {
			return nil, keyErr
		}
		keys = append(keys, key)
	}
	vals, err := st.cli.WithContext(ctx).BatchGET(keys...)
	if err != nil {
		return nil, err
	}
	now := st.now().Unix()
	out := make([]ParamsHistoryEntry, 0, len(vals))
	seenCur := false
	for _, rv := range vals {
		var h paramsHistStored
		if err := json.Unmarshal([]byte(rv.String()), &h); err != nil {
			return nil, err
		}
		if h.SavedAt > 0 && now-h.SavedAt > paramsHistTTLSeconds {
			continue
		}
		if h.Version == cur.Version {
			seenCur = true
		}
		out = append(out, ParamsHistoryEntry{Version: h.Version, SavedAt: h.SavedAt, Actor: h.Actor})
	}
	if !seenCur {
		out = append(out, st.ensureCurrentParamsHist(ctx, cur, track))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out, nil
}

// getParamsHistDetail 读本轨单版本详情;不存在或已过 180 天返回 (nil, nil)。
func (st *store) getParamsHistDetail(ctx context.Context, version int64, track ConfigTrack) (*ParamsHistoryDetail, bool, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, false, err
	}
	key, err := paramsHistKey(track, version)
	if err != nil {
		return nil, false, err
	}
	rv, err := st.cli.WithContext(ctx).GET(key)
	if err != nil {
		return nil, false, err
	}
	if rv.Empty() {
		return nil, false, nil
	}
	var h paramsHistStored
	if err := json.Unmarshal([]byte(rv.String()), &h); err != nil {
		return nil, false, err
	}
	if h.SavedAt > 0 && st.now().Unix()-h.SavedAt > paramsHistTTLSeconds {
		return nil, false, nil
	}
	return &ParamsHistoryDetail{
		ParamsHistoryEntry: ParamsHistoryEntry{Version: h.Version, SavedAt: h.SavedAt, Actor: h.Actor},
		Payload:            h.Payload,
	}, true, nil
}

// ---- 旧 V3 版本化键只读别名(配置域统一迁移期路由用,永不改写) ----

// getParamsV3Legacy 读旧 params:v3:current;不存在返回 (nil, false, nil)。
func (st *store) getParamsV3Legacy(ctx context.Context) (*ParamsRow, bool, error) {
	rv, err := st.cli.WithContext(ctx).GET(keyParamsV3)
	if err != nil {
		return nil, false, err
	}
	if rv.Empty() {
		return nil, false, nil
	}
	var ps paramsStored
	if err := json.Unmarshal([]byte(rv.String()), &ps); err != nil {
		return nil, false, err
	}
	return &ParamsRow{Version: ps.Version, Payload: ps.Payload}, true, nil
}

// getParamsHistV3Detail 读旧 params:v3:hist:<version>;不存在或已过 180 天返回 (nil, false, nil)。
func (st *store) getParamsHistV3Detail(ctx context.Context, version int64) (*ParamsHistoryDetail, bool, error) {
	rv, err := st.cli.WithContext(ctx).GET(keyParamsHistV3 + strconv.FormatInt(version, 10))
	if err != nil {
		return nil, false, err
	}
	if rv.Empty() {
		return nil, false, nil
	}
	var h paramsHistStored
	if err := json.Unmarshal([]byte(rv.String()), &h); err != nil {
		return nil, false, err
	}
	if h.SavedAt > 0 && st.now().Unix()-h.SavedAt > paramsHistTTLSeconds {
		return nil, false, nil
	}
	return &ParamsHistoryDetail{
		ParamsHistoryEntry: ParamsHistoryEntry{Version: h.Version, SavedAt: h.SavedAt, Actor: h.Actor},
		Payload:            h.Payload,
	}, true, nil
}

// paramLocksV3Legacy 读旧 params:v3:locks 索引(按阈值升序);不存在返回空表。
func (st *store) paramLocksV3Legacy(ctx context.Context) ([]ParamLockEntry, error) {
	rv, err := st.cli.WithContext(ctx).GET(keyParamsLockIdxV3)
	if err != nil {
		return nil, err
	}
	if rv.Empty() {
		return []ParamLockEntry{}, nil
	}
	var entries []ParamLockEntry
	if err := json.Unmarshal([]byte(rv.String()), &entries); err != nil {
		return nil, err
	}
	sortParamLocks(entries)
	return entries, nil
}

// paramLockV3Legacy 读旧 params:v3:lock:<id> 详情;不存在返回 (nil, false, nil)。
func (st *store) paramLockV3Legacy(ctx context.Context, id int64) (*ParamLockDetail, bool, error) {
	rv, err := st.cli.WithContext(ctx).GET(keyParamsLockV3 + strconv.FormatInt(id, 10))
	if err != nil {
		return nil, false, err
	}
	if rv.Empty() {
		return nil, false, nil
	}
	var ls paramLockStored
	if err := json.Unmarshal([]byte(rv.String()), &ls); err != nil {
		return nil, false, err
	}
	return &ParamLockDetail{
		ParamLockEntry: ParamLockEntry{
			ID: ls.ID, MaxClientVersion: ls.MaxClientVersion, Version: ls.Version,
			CreatedAt: ls.CreatedAt, Actor: ls.Actor,
		},
		Payload: ls.Payload,
	}, true, nil
}

// ---- 参数锁定线(配置版本锁定,见 paramlock.go) ----

// paramLockStored 锁定线快照落库形态;payload 紧凑。无 TTL——锁定线要长期服务存量老客户端,
// 让它过期等于把那批客户端打死。
type paramLockStored struct {
	ID               int64           `json:"id"`
	MaxClientVersion string          `json:"max_client_version"`
	Payload          json.RawMessage `json:"payload"`
	Version          int64           `json:"version"`
	CreatedAt        int64           `json:"created_at"`
	Actor            string          `json:"actor"`
}

// sortParamLocks 索引按阈值升序(同阈值按 ID);路由取「阈值 >= 客户端版本」中最小者,
// 排好序也让管理端列表天然按客户端版本从老到新排列。
func sortParamLocks(idx []ParamLockEntry) {
	sort.Slice(idx, func(i, j int) bool {
		if c := compareVersion(idx[i].MaxClientVersion, idx[j].MaxClientVersion); c != 0 {
			return c < 0
		}
		return idx[i].ID < idx[j].ID
	})
}

// readParamLockIdx 读本轨索引;exists 区分「行不存在」与「行存在但为空表」。
func (st *store) readParamLockIdx(ctx context.Context, track ConfigTrack) (entries []ParamLockEntry, exists bool, err error) {
	err = validateConfigTrack(track)
	if err != nil {
		return nil, false, err
	}
	key, err := paramsLockIdxKey(track)
	if err != nil {
		return nil, false, err
	}
	rv, err := st.cli.WithContext(ctx).GET(key)
	if err != nil {
		return nil, false, err
	}
	if rv.Empty() {
		return []ParamLockEntry{}, false, nil
	}
	if err := json.Unmarshal([]byte(rv.String()), &entries); err != nil {
		return nil, false, err
	}
	sortParamLocks(entries)
	return entries, true, nil
}

// paramLocks 锁定线列表(按阈值升序,不含 payload)。
func (st *store) paramLocks(ctx context.Context, track ConfigTrack) ([]ParamLockEntry, error) {
	entries, _, err := st.readParamLockIdx(ctx, track)
	return entries, err
}

// paramLock 读本轨单条锁定线详情(含 payload);不存在返回 (nil, false, nil)。
func (st *store) paramLock(ctx context.Context, id int64, track ConfigTrack) (*ParamLockDetail, bool, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, false, err
	}
	key, err := paramsLockKey(track, id)
	if err != nil {
		return nil, false, err
	}
	rv, err := st.cli.WithContext(ctx).GET(key)
	if err != nil {
		return nil, false, err
	}
	if rv.Empty() {
		return nil, false, nil
	}
	var ls paramLockStored
	if err := json.Unmarshal([]byte(rv.String()), &ls); err != nil {
		return nil, false, err
	}
	return &ParamLockDetail{
		ParamLockEntry: ParamLockEntry{
			ID: ls.ID, MaxClientVersion: ls.MaxClientVersion, Version: ls.Version,
			CreatedAt: ls.CreatedAt, Actor: ls.Actor,
		},
		Payload: ls.Payload,
	}, true, nil
}

// mutateParamLockIdx 读本轨索引 → mutate → 原结构整值 CAS 写回本轨索引键。
func (st *store) mutateParamLockIdx(ctx context.Context, mutate func([]ParamLockEntry) []ParamLockEntry, track ConfigTrack) error {
	err := validateConfigTrack(track)
	if err != nil {
		return err
	}
	key, err := paramsLockIdxKey(track)
	if err != nil {
		return err
	}
	cur, exists, err := st.readParamLockIdx(ctx, track)
	if err != nil {
		return err
	}
	next := mutate(cur)
	sortParamLocks(next)
	newJSON := mustMarshal(next)
	var ok bool
	if exists {
		ok, err = st.cli.WithContext(ctx).SETCAS(key, redimo.StringValue{S: newJSON},
			redimo.StringValue{S: mustMarshal(cur)}, true)
	} else {
		ok, err = st.cli.WithContext(ctx).SETCAS(key, redimo.StringValue{S: newJSON}, nil, false)
	}
	if err != nil {
		return err
	}
	if !ok {
		return cerr(CodeServerBusy, "锁定配置索引被并发修改,请重试")
	}
	return nil
}

// putParamLock 新建本轨锁定线:先写 detail,再 CAS 推本轨索引。
func (st *store) putParamLock(ctx context.Context, e ParamLockEntry, payload json.RawMessage, track ConfigTrack) error {
	err := validateConfigTrack(track)
	if err != nil {
		return err
	}
	key, err := paramsLockKey(track, e.ID)
	if err != nil {
		return err
	}
	if _, err := st.cli.WithContext(ctx).CreateTypeIfAbsent(key, redimo.TypeString, 0, st.now().Unix()); err != nil {
		return err
	}
	if _, err := st.cli.WithContext(ctx).SET(key, mustMarshal(paramLockStored{
		ID: e.ID, MaxClientVersion: e.MaxClientVersion, Payload: compactRaw(payload),
		Version: e.Version, CreatedAt: e.CreatedAt, Actor: e.Actor,
	})); err != nil {
		return err
	}
	return st.mutateParamLockIdx(ctx, func(cur []ParamLockEntry) []ParamLockEntry {
		out := make([]ParamLockEntry, 0, len(cur)+1)
		out = append(out, cur...)
		return append(out, e)
	}, track)
}

// deleteParamLock 先摘本轨索引再删本轨 detail。
func (st *store) deleteParamLock(ctx context.Context, id int64, track ConfigTrack) error {
	err := validateConfigTrack(track)
	if err != nil {
		return err
	}
	key, err := paramsLockKey(track, id)
	if err != nil {
		return err
	}
	if err := st.mutateParamLockIdx(ctx, func(cur []ParamLockEntry) []ParamLockEntry {
		out := make([]ParamLockEntry, 0, len(cur))
		for _, l := range cur {
			if l.ID != id {
				out = append(out, l)
			}
		}
		return out
	}, track); err != nil {
		return err
	}
	_, err = st.cli.WithContext(ctx).DEL(key)
	return err
}

// itoa 十进制格式化(存储层与业务层共用)。
func itoa(v int64) string { return strconv.FormatInt(v, 10) }

// ---- 枚举与列表(无 GSI:ScanMetaKeys 扫描 meta 键 + 前缀过滤 + BatchGET) ----

// scanKeysPage 扫一页 meta 键(ScanMetaKeys 单页)并按前缀过滤;
// 返回本页逻辑键与底层 LastEvaluatedKey(供调用方编游标,空 map=已到表尾)。
// limit ≤0 不设页大小(由 DynamoDB 决定);>0 时每页最多评估 limit 个 meta 项
// (滤前计数,页内可能 0 个匹配键但仍有 LEK,调用方须按 LEK 续扫)。
func (st *store) scanKeysPage(ctx context.Context, prefix string, start map[string]types.AttributeValue, limit int32) ([]string, map[string]types.AttributeValue, error) {
	pks, last, err := st.cli.WithContext(ctx).ScanMetaKeys(limit, start, st.now().Unix())
	if err != nil {
		return nil, nil, err
	}
	out := make([]string, 0, len(pks))
	for _, pk := range pks {
		if strings.HasPrefix(pk, prefix) {
			out = append(out, pk)
		}
	}
	return out, last, nil
}

// scanKeys 扫描全部带 meta 的键,翻页取尽,按前缀过滤返回逻辑键名(含前缀)。
func (st *store) scanKeys(ctx context.Context, prefix string) ([]string, error) {
	var out []string
	var start map[string]types.AttributeValue
	for pages := 0; pages < 1000; pages++ { // 翻页兜底上限,防失控
		keys, last, err := st.scanKeysPage(ctx, prefix, start, 0)
		if err != nil {
			return nil, err
		}
		out = append(out, keys...)
		if len(last) == 0 {
			return out, nil
		}
		start = last
	}
	return out, nil
}

// listCards 枚举全部卡键并批量取值反序列化(过滤/排序/分页由调用方做)。
func (st *store) listCards(ctx context.Context) ([]*Card, error) {
	keys, err := st.scanKeys(ctx, keyCard)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return []*Card{}, nil
	}
	vals, err := st.cli.WithContext(ctx).BatchGET(keys...)
	if err != nil {
		return nil, err
	}
	out := make([]*Card, 0, len(keys))
	for _, k := range keys {
		rv, ok := vals[k]
		if !ok {
			continue
		}
		var cs cardStored
		if err := json.Unmarshal([]byte(rv.String()), &cs); err != nil {
			return nil, err
		}
		out = append(out, storedToCard(&cs))
	}
	return out, nil
}

// listUsers 枚举全部账户键并批量取值,按用户名升序(与现状一致)。
func (st *store) listUsers(ctx context.Context) ([]User, error) {
	keys, err := st.scanKeys(ctx, keyUser)
	if err != nil {
		return nil, err
	}
	out := make([]User, 0, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	vals, err := st.cli.WithContext(ctx).BatchGET(keys...)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		rv, ok := vals[k]
		if !ok {
			continue
		}
		var us userStored
		if err := json.Unmarshal([]byte(rv.String()), &us); err != nil {
			return nil, err
		}
		out = append(out, *storedToUser(&us))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out, nil
}

// ---- 账户 ----

// getUser 读账户(强一致);不存在返回 (nil, nil)。
func (st *store) getUser(ctx context.Context, username string) (*User, error) {
	rv, err := st.cli.WithContext(ctx).GET(keyUser + username)
	if err != nil {
		return nil, err
	}
	if rv.Empty() {
		return nil, nil
	}
	var us userStored
	if err := json.Unmarshal([]byte(rv.String()), &us); err != nil {
		return nil, err
	}
	return storedToUser(&us), nil
}

// createUser 建号:CreateTypeIfAbsent 建 meta(可枚举)+ SETNX 语义写值;撞名返回 ok=false。
func (st *store) createUser(ctx context.Context, u *User) (bool, error) {
	key := keyUser + u.Username
	if _, err := st.cli.WithContext(ctx).CreateTypeIfAbsent(key, redimo.TypeString, 0, st.now().Unix()); err != nil {
		return false, err
	}
	return st.cli.WithContext(ctx).SET(key, mustMarshal(userToStored(u)), redimo.IfNotExists)
}

// casUser 整值 CAS 兜 version/pass_epoch 乐观锁。返回 ok。
func (st *store) casUser(ctx context.Context, old *User, mutate func(*User)) (bool, error) {
	oldJSON := mustMarshal(userToStored(old))
	next := *old
	mutate(&next)
	newJSON := mustMarshal(userToStored(&next))
	return st.cli.WithContext(ctx).SETCAS(keyUser+old.Username, redimo.StringValue{S: newJSON}, redimo.StringValue{S: oldJSON}, true)
}

// deleteUser 条件硬删:整值 CAS 写空串哨兵(GET 判 Empty → 逻辑删除即时生效,
// ResolveSession 查库即 401),随后 DEL 物理清理(best-effort)。审计链在
// audit:__admin__#<u> 异键,不随账号删。返回 ok=false 表示并发冲突。
func (st *store) deleteUser(ctx context.Context, old *User) (bool, error) {
	key := keyUser + old.Username
	ok, err := st.cli.WithContext(ctx).SETCAS(key,
		redimo.StringValue{S: ""}, redimo.StringValue{S: mustMarshal(userToStored(old))}, true)
	if err != nil || !ok {
		return ok, err
	}
	_, _ = st.cli.WithContext(ctx).DEL(key)
	return true, nil
}

// ---- 审计(Hash:HSET 追加 / HScanPage 顺序读,基表 Query 不依赖 LSI) ----
//
// 选型:List 的读(LRANGE→lLen)走 LSI( Query idx Select=Count),与「省 LSI/省写放大」冲突;
// Hash 的读(HScanPage)是基表 Query(pk + sk 升序),字段名直接复用现有 auditSK(ts#seq#rand)
// ——其 13 位补零 ts 前缀使 sk 字节序=时间序,追加序天然保序;HSET 单字段为 1 次 UpdateItem
// (不建 meta、不进 LSI),与现状单条审计 Put 同为 1 WCU。审计键无需进 ScanMetaKeys(按 pk 直读)。

// appendAudit 向 audit:<pk> 追加一条审计(字段=auditSK(ts),值=条目 JSON 内嵌 ts)。
// 失败仅由调用方记日志,不回滚业务态(D1=A)。
func (st *store) appendAudit(ctx context.Context, pk string, e auditEntry) error {
	e.TS = st.now().Unix()
	_, err := st.cli.WithContext(ctx).HSET(keyAudit+pk, auditSK(e.TS), mustMarshal(e))
	return err
}

// auditList 读某 pk 的整条审计链(HScanPage 基表 Query,sk 升序=时间升序),下发形态 []map[string]any。
// 每条附 sk 字段(=auditSK)供管理端解析 ts,与现状下发的 sk 键保持一致。
func (st *store) auditList(ctx context.Context, pk string) ([]map[string]any, error) {
	key := keyAudit + pk
	out := make([]map[string]any, 0, 64)
	var start map[string]types.AttributeValue
	for pages := 0; pages < 100; pages++ { // 翻页取尽;单 pk 审计量级小,100 页兜底
		fields, last, err := st.cli.WithContext(ctx).HScanPage(key, 0, start)
		if err != nil {
			return nil, err
		}
		for _, f := range fields {
			var m map[string]any
			if err := json.Unmarshal([]byte(f.Value.String()), &m); err != nil {
				return nil, err
			}
			m["sk"] = f.Field
			out = append(out, m)
		}
		if len(last) == 0 {
			break
		}
		start = last
	}
	return out, nil
}

// ---- 限频与防重放 ----

// hit 固定窗口计数:窗口序号编进键(rl:<scope>:<id>:<win>),INCR 原子自增,返回本窗口第 n 次。
// 窗口滚动=换键(旧键不再命中);首写(n==1)补 meta + SetExpire(windowSec*2) 让旧窗键过期。
func (st *store) hit(ctx context.Context, scope, id string, windowSec int64) (int64, error) {
	now := st.now().Unix()
	win := now / windowSec
	key := keyRate + scope + ":" + id + ":" + itoa(win)
	n, err := st.cli.WithContext(ctx).INCR(key)
	if err != nil {
		return 0, err
	}
	if n == 1 { // 本窗口首写:补 meta 与过期(后续命中仅 1 WCU)
		if _, err := st.cli.WithContext(ctx).CreateTypeIfAbsent(key, redimo.TypeString, 0, now); err != nil {
			return n, err
		}
		if _, err := st.cli.WithContext(ctx).SetExpire(key, now+windowSec*2); err != nil {
			return n, err
		}
	}
	return n, nil
}

// rateFailStored 失败锁值{fails, locked_until}。
type rateFailStored struct {
	Fails       int64 `json:"fails"`
	LockedUntil int64 `json:"locked_until"`
}

// failLock 记录一次失败;达 limit 则置 locked_until=now+lockSec 并清零 fails,返回 lockSec(>0 锁定);
// 未达返回 0。读改写用整值 SETCAS,并发下同 (scope,id) 极少,有限重试兜底。
func (st *store) failLock(ctx context.Context, scope, id string, limit, lockSec int64) (int64, error) {
	key := keyRateFail + scope + ":" + id
	for attempt := 0; attempt < 3; attempt++ {
		now := st.now().Unix()
		var old rateFailStored
		exists := false
		var oldJSON string
		rv, err := st.cli.WithContext(ctx).GET(key)
		if err != nil {
			return 0, err
		}
		if !rv.Empty() {
			exists = true
			oldJSON = rv.String()
			if err := json.Unmarshal([]byte(oldJSON), &old); err != nil {
				return 0, err
			}
		}
		next := rateFailStored{Fails: old.Fails + 1, LockedUntil: old.LockedUntil}
		tripped := next.Fails >= limit
		if tripped {
			next.LockedUntil = now + lockSec
			next.Fails = 0
		}
		newJSON := mustMarshal(next)
		var ok bool
		if exists {
			ok, err = st.cli.WithContext(ctx).SETCAS(key, redimo.StringValue{S: newJSON}, redimo.StringValue{S: oldJSON}, true)
		} else {
			ok, err = st.cli.WithContext(ctx).SETCAS(key, redimo.StringValue{S: newJSON}, nil, false)
		}
		if err != nil {
			return 0, err
		}
		if !ok {
			continue // 并发冲突,重读重试
		}
		if tripped {
			return lockSec, nil
		}
		return 0, nil
	}
	return 0, cerr(CodeServerBusy, "限频计数并发冲突,请重试")
}

// lockedFor 查询锁定剩余秒(0=未锁)。
func (st *store) lockedFor(ctx context.Context, scope, id string) (int64, error) {
	rv, err := st.cli.WithContext(ctx).GET(keyRateFail + scope + ":" + id)
	if err != nil || rv.Empty() {
		return 0, err
	}
	var rf rateFailStored
	if err := json.Unmarshal([]byte(rv.String()), &rf); err != nil {
		return 0, err
	}
	if rem := rf.LockedUntil - st.now().Unix(); rem > 0 {
		return rem, nil
	}
	return 0, nil
}

// resetFail 成功路径清零失败计数。
func (st *store) resetFail(ctx context.Context, scope, id string) error {
	_, err := st.cli.WithContext(ctx).DEL(keyRateFail + scope + ":" + id)
	return err
}

// burnNonce 烧 nonce:CreateTypeIfAbsent 的存在性即「已烧」标记(7200s 过期后同 nonce 可重用)。
// 返回 created=false 表示已存在(未过期)→ 调用方判 REPLAY。过期不变量:nonceTTLSec ≥ 2×tsSkewSec。
func (st *store) burnNonce(ctx context.Context, nonce string) (bool, error) {
	now := st.now().Unix()
	key := keyNonce + nonce
	created, err := st.cli.WithContext(ctx).CreateTypeIfAbsent(key, redimo.TypeString, 0, now)
	if err != nil {
		return false, err
	}
	if !created {
		return false, nil
	}
	if _, err := st.cli.WithContext(ctx).SetExpire(key, now+nonceTTLSec); err != nil {
		return false, err
	}
	return true, nil
}

// ---- 迁移契约(cmd/migrateredimo 专用)----
//
// 以下 Marshal* 产出与落库契约逐字节一致的 JSON。迁移工具只许经这些函数写值:
// 字段序/omitempty 任一漂移都会让后续 SETCAS 整值基线永不匹配(静默全灭),故收口在此。

// MarshalStoredCard 卡落库 JSON(含 param_key_enc)。
func MarshalStoredCard(c *Card) string { return mustMarshal(cardToStored(c)) }

// MarshalStoredUser 账户落库 JSON(含 pass_hash)。
func MarshalStoredUser(u *User) string { return mustMarshal(userToStored(u)) }

// MarshalStoredParams 参数当前态落库 JSON(payload 统一 compact)。
func MarshalStoredParams(version int64, payload json.RawMessage) string {
	return mustMarshal(paramsStored{Version: version, Payload: compactRaw(payload)})
}

// MarshalStoredParamsHist 参数历史落库 JSON(payload 统一 compact)。
func MarshalStoredParamsHist(version int64, payload json.RawMessage, savedAt int64, actor string) string {
	return mustMarshal(paramsHistStored{Version: version, Payload: compactRaw(payload), SavedAt: savedAt, Actor: actor})
}

// MarshalStoredAudit 审计元素落库 JSON(ts 内嵌;field 由迁移方取旧 sk 原样保留)。
func MarshalStoredAudit(actor, action, cardKey, reason, detail string, ts int64) string {
	return mustMarshal(auditEntry{Actor: actor, Action: action, CardKey: cardKey, Reason: reason, Detail: detail, TS: ts})
}
