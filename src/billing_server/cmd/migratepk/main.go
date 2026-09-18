// migratepk 一次性数据迁移工具(remove-project-concept design §7):把 cardkey/audit 表里
// 以 fengshen# 为前缀的主键扁平化。DynamoDB 主键不可原地改,故卡行走事务 Delete 旧 + Put 新。
// 全程操作原始 map[string]types.AttributeValue(不经 Card struct 往返),确保 param_key_enc
// 等所有属性逐字节保留、不丢未知属性——这是 3 个已激活用户"无感"的命门(ParamAAD/WrapAAD 不含
// project,密文与迁移无关,只要 param_key_enc 原样搬迁即可)。
//
// 用法:
//
//	go run ./cmd/migratepk            // dry-run(默认):只打印迁移计划与 param_key_enc 基线,不写
//	go run ./cmd/migratepk --apply    // 实际执行迁移
//
// 环境:DDB_ENDPOINT(可选;本地容器如 http://127.0.0.1:8000,留空走真实 AWS)、
// AWS_REGION(默认 us-east-1)、TABLE_CARDS/TABLE_AUDIT(默认 dynamo_fengshen_cardkey/_audit)。
// 幂等:Put 带 attribute_not_exists(pk),重跑时已迁移行触发条件失败即跳过(记为 already)。
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const (
	fengshenPrefix = "fengshen#"       // 旧多租户 pk/gsi 命名空间前缀
	noncePrefix    = "fengshen#nonce#" // 防重放行:有 TTL,不迁移,任其 10min 自然过期
	residuePrefix  = "smk490435#"      // 历史测试残留:cardkey 表有 Delete 权限,直接删
	rlPrefix       = "rl#"             // 限频行:本就无前缀,不动
)

// errAlreadyMigrated 事务/Put 条件失败(新行已存在或旧行已不在)= 幂等重跑,视为已迁移。
var errAlreadyMigrated = errors.New("already migrated")

// Report 迁移统计与自校验结果(main 打印、测试断言用)。
type Report struct {
	CardMigrated       int               // fengshen# 卡/参数行 → 扁平(计划或已执行)
	CardDeletedResidue int               // smk490435# 残留删除
	CardSkipNonce      int               // fengshen#nonce# 跳过
	CardSkipRL         int               // rl# 跳过
	CardSkipFlat       int               // 已扁平跳过
	CardAlready        int               // 幂等:新行已存在,跳过
	AuditCopied        int               // fengshen# 审计行 → 裸 pk 副本(去 project 列)
	AuditSkipFlat      int               // 非 fengshen# 审计行跳过
	AuditAlready       int               // 幂等:副本已存在,跳过
	ActivatedCards     int               // 带 param_key_enc 的激活卡数
	ParamKeyHashes     map[string]string // 扁平卡 key → param_key_enc 的 SHA256(apply 后为迁移后值)
	ParamKeyHashOK     bool              // 迁移前后 SHA256 全一致
	ResidualFengshen   int               // (apply 后)仍带 fengshen# 前缀(除 nonce)的行数,应为 0
}

func main() {
	dryRun := flag.Bool("dry-run", false, "只打印计划不写(默认行为)")
	apply := flag.Bool("apply", false, "实际执行迁移写入")
	flag.Parse()
	if *dryRun && *apply {
		log.Fatal("--dry-run 与 --apply 互斥")
	}

	ctx := context.Background()
	db, cardsTable, auditTable := newDB(ctx)
	mode := "DRY-RUN(只打印计划,不写)"
	if *apply {
		mode = "APPLY(实际写入)"
	}
	fmt.Printf("migratepk %s: cards=%s audit=%s\n\n", mode, cardsTable, auditTable)

	rep, err := migrate(ctx, db, cardsTable, auditTable, *apply, os.Stdout)
	if err != nil {
		log.Fatalf("迁移失败: %v", err)
	}
	printSummary(rep, *apply)

	// apply 模式硬校验:残留 fengshen#(除 nonce)必为 0,且激活卡 param_key_enc 前后 SHA256 一致。
	if *apply {
		if rep.ResidualFengshen != 0 {
			log.Fatalf("校验失败: 仍有 %d 行带 fengshen# 前缀(除 nonce)", rep.ResidualFengshen)
		}
		if !rep.ParamKeyHashOK {
			log.Fatal("校验失败: param_key_enc 迁移前后 SHA256 不一致(激活用户会失配)")
		}
	}
}

// newDB 构建 DynamoDB 客户端与表名。DDB_ENDPOINT 非空走本地容器(静态假凭据),否则走真实 AWS。
func newDB(ctx context.Context) (*dynamodb.Client, string, string) {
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
	return dynamodb.NewFromConfig(cfg),
		envOr("TABLE_CARDS", "dynamo_fengshen_cardkey"),
		envOr("TABLE_AUDIT", "dynamo_fengshen_cardkey_audit")
}

// migrate 全量扫描 cardkey/audit 两表,按 pk 前缀分派迁移。apply=false 只打印计划。
func migrate(ctx context.Context, db *dynamodb.Client, cardsTable, auditTable string, apply bool, out io.Writer) (*Report, error) {
	rep := &Report{ParamKeyHashes: map[string]string{}}

	cardItems, err := scanAll(ctx, db, cardsTable)
	if err != nil {
		return nil, fmt.Errorf("扫描 %s: %w", cardsTable, err)
	}
	before := collectParamKeyHashes(cardItems)
	rep.ActivatedCards = len(before)
	rep.ParamKeyHashes = before

	fmt.Fprintf(out, "== 授权码表 %s(%d 行)==\n", cardsTable, len(cardItems))
	if err := migrateCards(ctx, db, cardsTable, cardItems, apply, rep, out); err != nil {
		return nil, err
	}

	auditItems, err := scanAll(ctx, db, auditTable)
	if err != nil {
		return nil, fmt.Errorf("扫描 %s: %w", auditTable, err)
	}
	fmt.Fprintf(out, "\n== 审计表 %s(%d 行)==\n", auditTable, len(auditItems))
	if err := migrateAudit(ctx, db, auditTable, auditItems, apply, rep, out); err != nil {
		return nil, err
	}

	// 自校验:apply 后重扫,比对 param_key_enc 前后一致 + 统计残留前缀。
	if apply {
		post, err := scanAll(ctx, db, cardsTable)
		if err != nil {
			return nil, fmt.Errorf("迁移后复扫 %s: %w", cardsTable, err)
		}
		after := collectParamKeyHashes(post)
		rep.ParamKeyHashes = after
		rep.ParamKeyHashOK = hashesEqual(before, after)
		rep.ResidualFengshen = countResidualFengshen(post)
	} else {
		rep.ParamKeyHashOK = true // dry-run 不写,基线即结果
		rep.ResidualFengshen = countResidualFengshen(cardItems)
	}
	return rep, nil
}

// migrateCards 按 pk 前缀分派:fengshen#(非 nonce)剥前缀事务重建、smk490435# 删除、nonce/rl/裸 pk 跳过。
func migrateCards(ctx context.Context, db *dynamodb.Client, table string, items []map[string]types.AttributeValue, apply bool, rep *Report, out io.Writer) error {
	for _, it := range items {
		pk := pkOf(it)
		switch {
		case strings.HasPrefix(pk, noncePrefix):
			rep.CardSkipNonce++
			fmt.Fprintf(out, "  [skip-nonce]   %s(TTL 自然过期)\n", pk)
		case strings.HasPrefix(pk, fengshenPrefix):
			newItem := cloneItem(it)
			newItem["pk"] = stripFengshen(it["pk"])
			if v, ok := it["gsi1pk"]; ok {
				newItem["gsi1pk"] = stripFengshen(v)
			}
			if v, ok := it["gsi2pk"]; ok {
				newItem["gsi2pk"] = stripFengshen(v)
			}
			newPK := pkOf(newItem)
			if !apply {
				rep.CardMigrated++
				fmt.Fprintf(out, "  [plan-migrate] %s → %s\n", pk, newPK)
				continue
			}
			err := transactMigrate(ctx, db, table, newItem, it["pk"])
			switch {
			case errors.Is(err, errAlreadyMigrated):
				rep.CardAlready++
				fmt.Fprintf(out, "  [already]      %s(新行已存在,跳过)\n", newPK)
			case err != nil:
				return fmt.Errorf("迁移卡行 %s: %w", pk, err)
			default:
				rep.CardMigrated++
				fmt.Fprintf(out, "  [migrated]     %s → %s\n", pk, newPK)
			}
		case strings.HasPrefix(pk, residuePrefix):
			if !apply {
				rep.CardDeletedResidue++
				fmt.Fprintf(out, "  [plan-del]     %s(测试残留)\n", pk)
				continue
			}
			if err := deletePK(ctx, db, table, it["pk"]); err != nil {
				return fmt.Errorf("删除残留 %s: %w", pk, err)
			}
			rep.CardDeletedResidue++
			fmt.Fprintf(out, "  [deleted]      %s(测试残留)\n", pk)
		case strings.HasPrefix(pk, rlPrefix):
			rep.CardSkipRL++
			fmt.Fprintf(out, "  [skip-rl]      %s\n", pk)
		default:
			rep.CardSkipFlat++
		}
	}
	return nil
}

// migrateAudit fengshen# 行 → Put 裸 pk 副本(REMOVE project 列),不删旧行(IAM append-only,C-4)。
// 旧行对新 AuditList(查裸 pk)不可见,无害留存。__admin__# 账号行 pk 本就正确,跳过。
func migrateAudit(ctx context.Context, db *dynamodb.Client, table string, items []map[string]types.AttributeValue, apply bool, rep *Report, out io.Writer) error {
	for _, it := range items {
		pk := pkOf(it)
		if !strings.HasPrefix(pk, fengshenPrefix) {
			rep.AuditSkipFlat++
			continue
		}
		newItem := cloneItem(it)
		newItem["pk"] = stripFengshen(it["pk"])
		delete(newItem, "project") // 新审计契约无 project 列
		newPK := pkOf(newItem)
		if !apply {
			rep.AuditCopied++
			fmt.Fprintf(out, "  [plan-copy]    %s → %s(去 project 列,保留旧行)\n", pk, newPK)
			continue
		}
		_, err := db.PutItem(ctx, &dynamodb.PutItemInput{
			TableName:           aws.String(table),
			Item:                newItem,
			ConditionExpression: aws.String("attribute_not_exists(pk)"),
		})
		switch {
		case err == nil:
			rep.AuditCopied++
			fmt.Fprintf(out, "  [copied]       %s → %s\n", pk, newPK)
		case isCondFail(err):
			rep.AuditAlready++
			fmt.Fprintf(out, "  [audit-exists] %s(副本已存在,跳过)\n", newPK)
		default:
			return fmt.Errorf("回填审计 %s: %w", pk, err)
		}
	}
	return nil
}

// transactMigrate 原子:Put 新扁平行(条件 pk 不存在)+ Delete 旧前缀行(条件 pk 存在)。
// 任一条件失败(重跑)→ 整个事务取消,视为已迁移。
func transactMigrate(ctx context.Context, db *dynamodb.Client, table string, newItem map[string]types.AttributeValue, oldPK types.AttributeValue) error {
	_, err := db.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{Put: &types.Put{
				TableName:           aws.String(table),
				Item:                newItem,
				ConditionExpression: aws.String("attribute_not_exists(pk)"),
			}},
			{Delete: &types.Delete{
				TableName:           aws.String(table),
				Key:                 map[string]types.AttributeValue{"pk": oldPK},
				ConditionExpression: aws.String("attribute_exists(pk)"),
			}},
		},
	})
	if err != nil {
		var tce *types.TransactionCanceledException
		var ccf *types.ConditionalCheckFailedException
		if errors.As(err, &tce) || errors.As(err, &ccf) {
			return errAlreadyMigrated
		}
		return err
	}
	return nil
}

func deletePK(ctx context.Context, db *dynamodb.Client, table string, pk types.AttributeValue) error {
	_, err := db.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: aws.String(table),
		Key:       map[string]types.AttributeValue{"pk": pk},
	})
	return err
}

func isCondFail(err error) bool {
	var ccf *types.ConditionalCheckFailedException
	return errors.As(err, &ccf)
}

// scanAll 分页扫全表(数据量级小;生产约 13 行)。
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
			break
		}
		start = res.LastEvaluatedKey
	}
	return items, nil
}

func pkOf(it map[string]types.AttributeValue) string {
	if s, ok := it["pk"].(*types.AttributeValueMemberS); ok {
		return s.Value
	}
	return ""
}

func stripFengshen(av types.AttributeValue) types.AttributeValue {
	if s, ok := av.(*types.AttributeValueMemberS); ok && strings.HasPrefix(s.Value, fengshenPrefix) {
		return &types.AttributeValueMemberS{Value: strings.TrimPrefix(s.Value, fengshenPrefix)}
	}
	return av
}

// cloneItem 浅拷贝(不改动被共享的 AttributeValue,只替换 pk/gsi 条目与删 project 列)。
func cloneItem(it map[string]types.AttributeValue) map[string]types.AttributeValue {
	c := make(map[string]types.AttributeValue, len(it))
	for k, v := range it {
		c[k] = v
	}
	return c
}

// collectParamKeyHashes 返回 {扁平卡 key → param_key_enc 的 SHA256};仅激活卡有此属性。
// key 统一剥前缀,使迁移前(fengshen#<KEY>)与迁移后(<KEY>)可按同一 key 比对。
func collectParamKeyHashes(items []map[string]types.AttributeValue) map[string]string {
	m := map[string]string{}
	for _, it := range items {
		pke, ok := it["param_key_enc"].(*types.AttributeValueMemberS)
		if !ok {
			continue
		}
		key := strings.TrimPrefix(pkOf(it), fengshenPrefix)
		sum := sha256.Sum256([]byte(pke.Value))
		m[key] = hex.EncodeToString(sum[:])
	}
	return m
}

// countResidualFengshen 统计仍带 fengshen# 前缀(除 nonce)的行数;apply 后应为 0。
func countResidualFengshen(items []map[string]types.AttributeValue) int {
	n := 0
	for _, it := range items {
		pk := pkOf(it)
		if strings.HasPrefix(pk, fengshenPrefix) && !strings.HasPrefix(pk, noncePrefix) {
			n++
		}
	}
	return n
}

func hashesEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || va != vb {
			return false
		}
	}
	return true
}

func printSummary(rep *Report, applied bool) {
	fmt.Println("\n--- 迁移统计 ---")
	fmt.Printf("授权码表: 迁移 %d、删残留 %d、跳过 nonce %d、跳过 rl %d、已扁平 %d、幂等跳过 %d\n",
		rep.CardMigrated, rep.CardDeletedResidue, rep.CardSkipNonce, rep.CardSkipRL, rep.CardSkipFlat, rep.CardAlready)
	fmt.Printf("审计表:   回填 %d、非 fengshen# 跳过 %d、幂等跳过 %d\n",
		rep.AuditCopied, rep.AuditSkipFlat, rep.AuditAlready)
	fmt.Printf("激活卡 param_key_enc(%d 张)SHA256:\n", rep.ActivatedCards)
	for k, h := range rep.ParamKeyHashes {
		fmt.Printf("  %s → %s\n", k, h)
	}
	if applied {
		fmt.Printf("自校验(实测): fengshen#(除 nonce)残留 = %d(应为 0)、param_key_enc 前后一致 = %v\n",
			rep.ResidualFengshen, rep.ParamKeyHashOK)
	} else {
		fmt.Printf("自校验(计划): 待迁移 fengshen#(除 nonce)= %d 行;apply 后将比对 param_key_enc SHA256\n",
			rep.ResidualFengshen)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
