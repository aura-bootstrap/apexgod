// migrateprefix 一次性键改名工具(redimo 多项目共表):把 redimo 表里不带项目命名空间的
// 裸键(card:/user:/audit:/params:/batch:seq 等)逐 item 原样复制到 fengshen-slicer: 前缀键后删旧。
//
// 全程操作原始 map[string]types.AttributeValue(不经任何 struct):S/N/B 类型、meta 的 exp TTL、
// Hash 成员项全部逐字节保留——batch:seq 的 N 类型、param_key_enc 密文都不受影响。
// nonce:/rl: 临时键跳过(有 TTL,任其自然过期);已带 fengshen-slicer: 前缀的键跳过(幂等)。
//
// 用法:
//
//	go run ./cmd/migrateprefix            // dry-run(默认):只打印改名计划,不写
//	go run ./cmd/migrateprefix --apply    // 实际执行改名
//
// 环境:DDB_ENDPOINT(可选;本地容器如 http://127.0.0.1:8000,留空走真实 AWS)、
// AWS_REGION(默认 us-east-1)、TABLE_REDIMO(默认 redimo)。
// 执行后须立刻部署使用带前缀键的新二进制,中间旧代码读不到数据(空窗数十秒)。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const (
	keyNS       = "fengshen-slicer:" // 项目命名空间(与 core/store_redimo.go keyNS 一致)
	noncePrefix = "nonce:"           // 临时键:跳过,TTL 自然过期
	ratePrefix  = "rl:"              // 限频临时键:跳过(含 rl:fail:)
)

// Report 改名统计(main 打印、测试断言用)。
type Report struct {
	Renamed      int // 改名键数(apply)或计划数(dry-run)
	Items        int // 涉及 item 总数(值+meta+Hash 成员)
	SkipPrefixed int
	SkipTemp     int
	Residual     int // (apply 后)仍不带前缀的非临时键数,应为 0
}

func main() {
	dryRun := flag.Bool("dry-run", false, "只打印计划不写(默认行为)")
	apply := flag.Bool("apply", false, "实际执行改名")
	flag.Parse()
	if *dryRun && *apply {
		log.Fatal("--dry-run 与 --apply 互斥")
	}

	ctx := context.Background()
	db := newDB(ctx)
	table := envOr("TABLE_REDIMO", "redimo")
	mode := "DRY-RUN(只打印计划,不写)"
	if *apply {
		mode = "APPLY(实际写入)"
	}
	fmt.Printf("migrateprefix %s: table=%s ns=%s\n\n", mode, table, keyNS)

	rep, err := migrate(ctx, db, table, *apply, os.Stdout)
	if err != nil {
		log.Fatalf("改名失败: %v", err)
	}
	fmt.Printf("\n--- 改名统计 ---\n键: 改名 %d、已带前缀跳过 %d、临时键跳过 %d;item 共 %d\n",
		rep.Renamed, rep.SkipPrefixed, rep.SkipTemp, rep.Items)
	if *apply {
		fmt.Printf("自校验: 残留裸键 = %d(应为 0)\n", rep.Residual)
		if rep.Residual != 0 {
			log.Fatalf("校验失败: 仍有 %d 个裸键未改名", rep.Residual)
		}
	}
}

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

// migrate 扫全表按 pk 分组,裸键(非临时/非已前缀)逐 item 复制到前缀键后删旧。
func migrate(ctx context.Context, db *dynamodb.Client, table string, apply bool, out io.Writer) (*Report, error) {
	items, err := scanAll(ctx, db, table)
	if err != nil {
		return nil, fmt.Errorf("扫描 %s: %w", table, err)
	}
	// 按 pk 分组(同一键的值/meta/成员 item 一起搬)
	byPK := map[string][]map[string]types.AttributeValue{}
	var order []string
	for _, it := range items {
		pk := pkString(it)
		if _, seen := byPK[pk]; !seen {
			order = append(order, pk)
		}
		byPK[pk] = append(byPK[pk], it)
	}
	sort.Strings(order)

	rep := &Report{}
	for _, pk := range order {
		group := byPK[pk]
		switch {
		case strings.HasPrefix(pk, keyNS):
			rep.SkipPrefixed += len(group)
		case strings.HasPrefix(pk, noncePrefix) || strings.HasPrefix(pk, ratePrefix):
			rep.SkipTemp += len(group)
		default:
			rep.Renamed++
			rep.Items += len(group)
			fmt.Fprintf(out, "  [%s] %s → %s%s(%d item)\n",
				map[bool]string{true: "renamed", false: "plan   "}[apply], pk, keyNS, pk, len(group))
			if apply {
				if err := renameKey(ctx, db, table, pk, group); err != nil {
					return nil, err
				}
			}
		}
	}

	if apply {
		post, err := scanAll(ctx, db, table)
		if err != nil {
			return nil, fmt.Errorf("改名后复扫: %w", err)
		}
		seen := map[string]bool{}
		for _, it := range post {
			pk := pkString(it)
			if seen[pk] {
				continue
			}
			seen[pk] = true
			if !strings.HasPrefix(pk, keyNS) && !strings.HasPrefix(pk, noncePrefix) && !strings.HasPrefix(pk, ratePrefix) {
				rep.Residual++
			}
		}
	}
	return rep, nil
}

// renameKey 事务逐 item:Put 前缀键副本(条件不存在,幂等)+ Delete 旧 item。
// 副本已存在(重跑)时事务条件失败,退化为只删旧 item。
func renameKey(ctx context.Context, db *dynamodb.Client, table, oldPK string, group []map[string]types.AttributeValue) error {
	for _, it := range group {
		newItem := make(map[string]types.AttributeValue, len(it))
		for k, v := range it {
			newItem[k] = v
		}
		newItem["pk"] = &types.AttributeValueMemberB{Value: []byte(keyNS + oldPK)}
		_, err := db.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
			TransactItems: []types.TransactWriteItem{
				{Put: &types.Put{
					TableName:           aws.String(table),
					Item:                newItem,
					ConditionExpression: aws.String("attribute_not_exists(pk)"),
				}},
				{Delete: &types.Delete{
					TableName:           aws.String(table),
					Key:                 map[string]types.AttributeValue{"pk": it["pk"], "sk": it["sk"]},
					ConditionExpression: aws.String("attribute_exists(pk)"),
				}},
			},
		})
		if err != nil {
			if isTxnCondFail(err) {
				// 副本已存在(重跑):只删旧 item
				if _, derr := db.DeleteItem(ctx, &dynamodb.DeleteItemInput{
					TableName: aws.String(table),
					Key:       map[string]types.AttributeValue{"pk": it["pk"], "sk": it["sk"]},
				}); derr != nil {
					return fmt.Errorf("删旧 item %s: %w", oldPK, derr)
				}
				continue
			}
			return fmt.Errorf("改名 %s: %w", oldPK, err)
		}
	}
	return nil
}

func isTxnCondFail(err error) bool {
	var tce *types.TransactionCanceledException
	var ccf *types.ConditionalCheckFailedException
	return errors.As(err, &tce) || errors.As(err, &ccf)
}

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

// pkString 解 Binary pk 为字符串(redimo 表 pk 恒为 B 类型)。
func pkString(it map[string]types.AttributeValue) string {
	if b, ok := it["pk"].(*types.AttributeValueMemberB); ok {
		return string(b.Value)
	}
	return ""
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
