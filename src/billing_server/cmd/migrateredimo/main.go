// migrateredimo 一次性数据迁移工具(redimo-single-table design):把旧四表
// (cardkey/cardkey_audit/admin_user/params_hist)全量迁入单表 redimo(pk(B)+sk(B))。
//
// 写入一律经 core.MarshalStored* 迁移契约函数产 JSON(字节与 store 落库契约一致,
// 后续 SETCAS 基线才能匹配);param_key_enc 逐字节保留、绝不重加密(ParamAAD/WrapAAD
// 不含表结构,密文天然有效——已激活用户无感的命门)。
//
// 用法:
//
//	go run ./cmd/migrateredimo            // dry-run(默认):只打印迁移计划与哈希基线,不写
//	go run ./cmd/migrateredimo --apply    // 实际执行迁移 + 自校验
//
// 环境:DDB_ENDPOINT(可选;本地容器如 http://127.0.0.1:8000,留空走真实 AWS)、
// AWS_REGION(默认 us-east-1)、TABLE_CARDS/TABLE_AUDIT/TABLE_USERS/TABLE_PARAMS_HIST
// (旧四表名,默认 dynamo_fengshen_*)、TABLE_REDIMO(默认 redimo)。
// 幂等:卡/账户以存在性闸跳过(计 already),审计/历史同字节覆盖,重跑安全。
// nonce/rl 行不迁(有 TTL,任其自然过期)。
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	redimo "github.com/aura-studio/redimo/v2"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"fengshen-slicer/billingserver/internal/core"
)

// 旧表辅助行 pk(授权码表内的单例行与临时行)。
const (
	oldParamsRow   = "__params__"
	oldBatchSeqRow = "__batch_seq__"
	oldNoncePrefix = "nonce#"
	oldRLPrefix    = "rl#"
)

// 新表键前缀(与 core/store_redimo.go 一致,含 fengshen-slicer: 项目命名空间;迁移工具不反向依赖未导出常量,刻意显式重复)。
const (
	keyCard       = "fengshen-slicer:card:"
	keyParams     = "fengshen-slicer:params:current"
	keyBatchSeq   = "fengshen-slicer:batch:seq"
	keyUser       = "fengshen-slicer:user:"
	keyAudit      = "fengshen-slicer:audit:"
	keyParamsHist = "fengshen-slicer:params:hist:"
)

// Report 迁移统计与自校验结果(main 打印、测试断言用)。
type Report struct {
	Cards             int // 卡行迁移数(apply)或计划数(dry-run)
	CardsAlready      int
	Users             int
	UsersAlready      int
	AuditRows         int // 审计元素数(按条计)
	ParamsHist        int
	ParamsHistAlready int
	ParamsCurrent     bool // 旧表有 __params__ 单例行
	ParamsAlready     bool
	BatchSeq          bool // 旧表有 __batch_seq__ 单例行
	BatchSeqValue     int64
	BatchSeqAlready   bool
	SkipNonce         int
	SkipRL            int

	ActivatedHashes map[string]string // 卡 key → param_key_enc SHA256(迁移前基线)
	HashOK          bool              // apply 后重读比对结果
	CountsOK        bool              // apply 后行族计数核对结果
}

func main() {
	dryRun := flag.Bool("dry-run", false, "只打印计划不写(默认行为)")
	apply := flag.Bool("apply", false, "实际执行迁移写入")
	flag.Parse()
	if *dryRun && *apply {
		log.Fatal("--dry-run 与 --apply 互斥")
	}

	ctx := context.Background()
	db := newDB(ctx)
	names := tableNames{
		cards:  envOr("TABLE_CARDS", "dynamo_fengshen_cardkey"),
		audit:  envOr("TABLE_AUDIT", "dynamo_fengshen_cardkey_audit"),
		users:  envOr("TABLE_USERS", "dynamo_fengshen_admin_user"),
		hist:   envOr("TABLE_PARAMS_HIST", "dynamo_fengshen_params_hist"),
		redimo: envOr("TABLE_REDIMO", "redimo"),
	}
	mode := "DRY-RUN(只打印计划,不写)"
	if *apply {
		mode = "APPLY(实际写入)"
	}
	fmt.Printf("migrateredimo %s: %s/%s/%s/%s → %s\n\n",
		mode, names.cards, names.audit, names.users, names.hist, names.redimo)

	rep, err := migrate(ctx, db, names, *apply, os.Stdout)
	if err != nil {
		log.Fatalf("迁移失败: %v", err)
	}
	printSummary(rep, *apply)

	// apply 模式硬校验:param_key_enc 前后 SHA256 一致 + 行族计数一致;失败不删旧表。
	if *apply {
		if !rep.HashOK {
			log.Fatal("校验失败: param_key_enc 迁移前后 SHA256 不一致(激活用户会失配)")
		}
		if !rep.CountsOK {
			log.Fatal("校验失败: 行族计数不一致(见上明细)")
		}
	}
}

type tableNames struct {
	cards, audit, users, hist, redimo string
}

// newDB 构建 DynamoDB 客户端。DDB_ENDPOINT 非空走本地容器(静态假凭据),否则走真实 AWS。
func newDB(ctx context.Context) *dynamodb.Client {
	opts := []func(*config.LoadOptions) error{config.WithRegion(envOr("AWS_REGION", "us-east-1"))}
	if ep := os.Getenv("DDB_ENDPOINT"); ep != "" {
		opts = append(opts, config.WithBaseEndpoint(ep),
			config.WithCredentialsProvider(aws.CredentialsProviderFunc(
				func(context.Context) (aws.Credentials, error) {
					return aws.Credentials{AccessKeyID: "x", SecretAccessKey: "x"}, nil
				})))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		log.Fatalf("加载 AWS 配置: %v", err)
	}
	return dynamodb.NewFromConfig(cfg)
}

// migrate 全量扫旧四表 → 写 redimo(apply 时),随后自校验。apply=false 只打印计划。
func migrate(ctx context.Context, db *dynamodb.Client, names tableNames, apply bool, out io.Writer) (*Report, error) {
	rep := &Report{ActivatedHashes: map[string]string{}}
	cli := redimo.NewClient(db).Table(names.redimo).StronglyConsistent()
	now := time.Now().Unix()

	// ---- 授权码表:卡行 + __params__ + __batch_seq__ 两单例行 ----
	cardItems, err := scanAll(ctx, db, names.cards)
	if err != nil {
		return nil, fmt.Errorf("扫描 %s: %w", names.cards, err)
	}
	fmt.Fprintf(out, "== 授权码表 %s(%d 行)==\n", names.cards, len(cardItems))
	var paramsVersion int64
	var paramsPayload string
	for _, it := range cardItems {
		pk := sAttr(it, "pk")
		switch {
		case strings.HasPrefix(pk, oldNoncePrefix):
			rep.SkipNonce++
		case strings.HasPrefix(pk, oldRLPrefix):
			rep.SkipRL++
		case pk == oldParamsRow:
			rep.ParamsCurrent = true
			paramsVersion = nAttr(it, "version")
			paramsPayload = sAttr(it, "payload")
			fmt.Fprintf(out, "  [params]       version=%d\n", paramsVersion)
		case pk == oldBatchSeqRow:
			rep.BatchSeq = true
			rep.BatchSeqValue = nAttr(it, "seq")
			fmt.Fprintf(out, "  [batch-seq]    seq=%d\n", rep.BatchSeqValue)
		default:
			var c core.Card
			if err := attributevalue.UnmarshalMap(it, &c); err != nil {
				return nil, fmt.Errorf("解析卡行 %s: %w", pk, err)
			}
			if c.ParamKeyEnc != "" {
				sum := sha256.Sum256([]byte(c.ParamKeyEnc))
				rep.ActivatedHashes[c.PK] = hex.EncodeToString(sum[:])
			}
			if !apply {
				rep.Cards++
				fmt.Fprintf(out, "  [plan-card]    %s\n", MaskKey(pk))
				continue
			}
			created, err := cli.CreateTypeIfAbsent(keyCard+c.PK, redimo.TypeString, 0, now)
			if err != nil {
				return nil, fmt.Errorf("建卡 meta %s: %w", MaskKey(pk), err)
			}
			if !created {
				rep.CardsAlready++
				fmt.Fprintf(out, "  [already]      %s\n", MaskKey(pk))
				continue
			}
			if _, err := cli.SET(keyCard+c.PK, core.MarshalStoredCard(&c)); err != nil {
				return nil, fmt.Errorf("写卡 %s: %w", MaskKey(pk), err)
			}
			rep.Cards++
			fmt.Fprintf(out, "  [migrated]     %s\n", MaskKey(pk))
		}
	}
	if apply {
		// 参数当前态:已存在不覆盖(幂等)
		if rep.ParamsCurrent {
			if rv, err := cli.GET(keyParams); err != nil {
				return nil, err
			} else if !rv.Empty() {
				rep.ParamsAlready = true
			} else if _, err := cli.SET(keyParams, core.MarshalStoredParams(paramsVersion, json.RawMessage(paramsPayload))); err != nil {
				return nil, fmt.Errorf("写参数当前态: %w", err)
			}
		}
		// 批次计数器:store 以 rv.Int() 读(N 类型),故必须写 IntValue;
		// 「已存在」判定要求类型与值都对——误写成 S 的旧值会被重写修复(幂等)。
		if rep.BatchSeq {
			if rv, err := cli.GET(keyBatchSeq); err != nil {
				return nil, err
			} else if !rv.Empty() && rv.Int() == rep.BatchSeqValue {
				rep.BatchSeqAlready = true
			} else if _, err := cli.SET(keyBatchSeq, redimo.IntValue{I: rep.BatchSeqValue}); err != nil {
				return nil, fmt.Errorf("写批次计数器: %w", err)
			}
		}
	}

	// ---- 账户表 ----
	userItems, err := scanAll(ctx, db, names.users)
	if err != nil {
		return nil, fmt.Errorf("扫描 %s: %w", names.users, err)
	}
	fmt.Fprintf(out, "\n== 账户表 %s(%d 行)==\n", names.users, len(userItems))
	for _, it := range userItems {
		var u core.User
		if err := attributevalue.UnmarshalMap(it, &u); err != nil {
			return nil, fmt.Errorf("解析账户行 %s: %w", sAttr(it, "username"), err)
		}
		if !apply {
			rep.Users++
			fmt.Fprintf(out, "  [plan-user]    %s(role=%s)\n", u.Username, u.Role)
			continue
		}
		if _, err := cli.CreateTypeIfAbsent(keyUser+u.Username, redimo.TypeString, 0, now); err != nil {
			return nil, fmt.Errorf("建账户 meta %s: %w", u.Username, err)
		}
		ok, err := cli.SET(keyUser+u.Username, core.MarshalStoredUser(&u), redimo.IfNotExists)
		if err != nil {
			return nil, fmt.Errorf("写账户 %s: %w", u.Username, err)
		}
		if !ok {
			rep.UsersAlready++
			fmt.Fprintf(out, "  [already]      %s\n", u.Username)
			continue
		}
		rep.Users++
		fmt.Fprintf(out, "  [migrated]     %s(role=%s)\n", u.Username, u.Role)
	}

	// ---- 审计表:逐条搬到 audit:<pk> Hash(field=旧 sk 原样,值内嵌 ts)----
	auditItems, err := scanAll(ctx, db, names.audit)
	if err != nil {
		return nil, fmt.Errorf("扫描 %s: %w", names.audit, err)
	}
	// 按 (pk, sk) 升序排,保证写入顺序稳定(字段名本身即排序键,保序由存储层兜)
	sort.Slice(auditItems, func(i, j int) bool {
		pi, pj := sAttr(auditItems[i], "pk"), sAttr(auditItems[j], "pk")
		if pi != pj {
			return pi < pj
		}
		return sAttr(auditItems[i], "sk") < sAttr(auditItems[j], "sk")
	})
	fmt.Fprintf(out, "\n== 审计表 %s(%d 行)==\n", names.audit, len(auditItems))
	auditExpected := map[string]int{} // pk → 应迁元素数(verify 用 HLEN 核对)
	for _, it := range auditItems {
		pk, sk := sAttr(it, "pk"), sAttr(it, "sk")
		auditExpected[pk]++
		ts := parseAuditTS(sk)
		body := core.MarshalStoredAudit(sAttr(it, "actor"), sAttr(it, "action"), pk,
			sAttr(it, "reason"), sAttr(it, "detail"), ts)
		if !apply {
			rep.AuditRows++
			continue
		}
		if rv, err := cli.HGET(keyAudit+pk, sk); err != nil {
			return nil, fmt.Errorf("读审计 %s/%s: %w", pk, sk, err)
		} else if !rv.Empty() {
			continue // 同字段已存在(幂等;值同字节,不覆写)
		}
		if _, err := cli.HSET(keyAudit+pk, sk, body); err != nil {
			return nil, fmt.Errorf("写审计 %s/%s: %w", pk, sk, err)
		}
		rep.AuditRows++
	}
	fmt.Fprintf(out, "  审计元素 %d 条\n", rep.AuditRows)

	// ---- 参数历史表:params:hist:<version>(保留原 ttl;无 ttl 则 saved_at+180d)----
	histItems, err := scanAll(ctx, db, names.hist)
	if err != nil {
		return nil, fmt.Errorf("扫描 %s: %w", names.hist, err)
	}
	fmt.Fprintf(out, "\n== 参数历史表 %s(%d 行)==\n", names.hist, len(histItems))
	for _, it := range histItems {
		version := nAttr(it, "version")
		savedAt := nAttr(it, "saved_at")
		exp := nAttr(it, "ttl")
		if exp == 0 {
			exp = savedAt + 180*86400
		}
		key := keyParamsHist + strconv.FormatInt(version, 10)
		body := core.MarshalStoredParamsHist(version, json.RawMessage(sAttr(it, "payload")), savedAt, sAttr(it, "actor"))
		if !apply {
			rep.ParamsHist++
			fmt.Fprintf(out, "  [plan-hist]    version=%d\n", version)
			continue
		}
		created, err := cli.CreateTypeIfAbsent(key, redimo.TypeString, 0, now)
		if err != nil {
			return nil, fmt.Errorf("建历史 meta v%d: %w", version, err)
		}
		if !created {
			rep.ParamsHistAlready++
			fmt.Fprintf(out, "  [already]      version=%d\n", version)
			continue
		}
		if _, err := cli.SET(key, body); err != nil {
			return nil, fmt.Errorf("写历史 v%d: %w", version, err)
		}
		if _, err := cli.SetExpire(key, exp); err != nil {
			return nil, fmt.Errorf("写历史过期 v%d: %w", version, err)
		}
		rep.ParamsHist++
		fmt.Fprintf(out, "  [migrated]     version=%d\n", version)
	}

	// ---- 自校验:apply 后重读 redimo,比对 param_key_enc 哈希 + 行族计数 ----
	if apply {
		if err := verify(cli, rep, auditExpected); err != nil {
			return nil, err
		}
	} else {
		rep.HashOK = true
		rep.CountsOK = true
	}
	return rep, nil
}

// verify 迁移后自校验:重读 redimo 全量键,逐族核对计数与 param_key_enc SHA256。
func verify(cli redimo.Client, rep *Report, auditExpected map[string]int) error {
	// 卡:param_key_enc 哈希逐一比对
	rep.HashOK = true
	for key, want := range rep.ActivatedHashes {
		rv, err := cli.GET(keyCard + key)
		if err != nil {
			return fmt.Errorf("复校验读卡 %s: %w", MaskKey(key), err)
		}
		var v struct {
			ParamKeyEnc string `json:"param_key_enc"`
		}
		if rv.Empty() || json.Unmarshal([]byte(rv.String()), &v) != nil {
			rep.HashOK = false
			continue
		}
		sum := sha256.Sum256([]byte(v.ParamKeyEnc))
		if hex.EncodeToString(sum[:]) != want {
			rep.HashOK = false
		}
	}
	// 行族计数:枚举 meta 键按前缀统计(卡/账户/历史),审计按 HScanPage 全量点
	counts := map[string]int{}
	var start map[string]types.AttributeValue
	for {
		pks, last, err := cli.ScanMetaKeys(0, start, time.Now().Unix())
		if err != nil {
			return fmt.Errorf("复校验枚举: %w", err)
		}
		for _, pk := range pks {
			switch {
			case strings.HasPrefix(pk, keyCard):
				counts[keyCard]++
			case strings.HasPrefix(pk, keyUser):
				counts[keyUser]++
			case strings.HasPrefix(pk, keyParamsHist):
				counts[keyParamsHist]++
			}
		}
		if len(last) == 0 {
			break
		}
		start = last
	}
	// 审计计数:Hash 不建 meta 键,逐 pk 用 HLEN 与旧表行数核对。
	// 下限断言(>= 而非 ==):审计 append-only,迁移后新业务追加只会使计数增加。
	auditOK := true
	for pk, want := range auditExpected {
		n, err := cli.HLEN(keyAudit + pk)
		if err != nil {
			return fmt.Errorf("复校验审计 %s: %w", MaskKey(pk), err)
		}
		if int(n) < want {
			auditOK = false
		}
	}
	cardOK := counts[keyCard] == rep.Cards+rep.CardsAlready
	userOK := counts[keyUser] == rep.Users+rep.UsersAlready
	histOK := counts[keyParamsHist] == rep.ParamsHist+rep.ParamsHistAlready
	rep.CountsOK = cardOK && userOK && histOK && auditOK
	if !rep.CountsOK {
		return fmt.Errorf("行族计数失配: card=%d/%d user=%d/%d hist=%d/%d auditOK=%v",
			counts[keyCard], rep.Cards+rep.CardsAlready,
			counts[keyUser], rep.Users+rep.UsersAlready,
			counts[keyParamsHist], rep.ParamsHist+rep.ParamsHistAlready, auditOK)
	}
	return nil
}

// parseAuditTS 从旧 sk(ts#seq#rand,13 位补零 ts 首段)解出秒级时间戳;解析失败回 0。
func parseAuditTS(sk string) int64 {
	head, _, _ := strings.Cut(sk, "#")
	n, _ := strconv.ParseInt(head, 10, 64)
	return n
}

// MaskKey 日志/计划输出脱敏(授权码前4后4)。
func MaskKey(k string) string { return core.MaskCard(k) }

// scanAll 分页扫全表(数据量级小)。
func scanAll(ctx context.Context, db *dynamodb.Client, table string) ([]map[string]types.AttributeValue, error) {
	var items []map[string]types.AttributeValue
	var start map[string]types.AttributeValue
	for {
		res, err := db.Scan(ctx, &dynamodb.ScanInput{TableName: aws.String(table), ExclusiveStartKey: start})
		if err != nil {
			return nil, err
		}
		items = append(items, res.Items...)
		if len(res.LastEvaluatedKey) == 0 {
			return items, nil
		}
		start = res.LastEvaluatedKey
	}
}

func sAttr(it map[string]types.AttributeValue, k string) string {
	if v, ok := it[k].(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

func nAttr(it map[string]types.AttributeValue, k string) int64 {
	if v, ok := it[k].(*types.AttributeValueMemberN); ok {
		n, _ := strconv.ParseInt(v.Value, 10, 64)
		return n
	}
	return 0
}

func printSummary(rep *Report, applied bool) {
	fmt.Println("\n--- 迁移统计 ---")
	fmt.Printf("卡:       迁移 %d、幂等已存在 %d\n", rep.Cards, rep.CardsAlready)
	fmt.Printf("账户:     迁移 %d、幂等已存在 %d\n", rep.Users, rep.UsersAlready)
	fmt.Printf("审计:     元素 %d 条\n", rep.AuditRows)
	fmt.Printf("参数历史: 迁移 %d、幂等已存在 %d\n", rep.ParamsHist, rep.ParamsHistAlready)
	fmt.Printf("单例行:   params_current=%v(已存在=%v) batch_seq=%v(值=%d,已存在=%v)\n",
		rep.ParamsCurrent, rep.ParamsAlready, rep.BatchSeq, rep.BatchSeqValue, rep.BatchSeqAlready)
	fmt.Printf("跳过:     nonce %d、rl %d(临时行不迁,任其自然过期)\n", rep.SkipNonce, rep.SkipRL)
	fmt.Printf("激活卡 param_key_enc(%d 张)SHA256 基线:\n", len(rep.ActivatedHashes))
	keys := make([]string, 0, len(rep.ActivatedHashes))
	for k := range rep.ActivatedHashes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("  %s → %s\n", MaskKey(k), rep.ActivatedHashes[k])
	}
	if applied {
		fmt.Printf("自校验(实测): param_key_enc 前后一致 = %v、行族计数一致 = %v\n", rep.HashOK, rep.CountsOK)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
