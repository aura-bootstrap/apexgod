package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"sort"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"fengshen-slicer/billingserver/internal/core"
)

type Report struct {
	Cards     int
	Complete  int
	Repaired  int
	Conflicts int
	Verified  bool
	Ready     bool
}

type cardSnapshot struct {
	card *core.Card
	raw  string
}

func main() {
	dryRun := flag.Bool("dry-run", false, "只打印计划不写(默认行为)")
	apply := flag.Bool("apply", false, "实际回填并在验证后置 ready")
	flag.Parse()
	if *dryRun && *apply {
		log.Fatal("--dry-run 与 --apply 互斥")
	}
	ctx := context.Background()
	db := newDB(ctx)
	table := envOr("TABLE_REDIMO", "redimo")
	report, err := backfill(ctx, db, table, *apply, os.Stdout)
	if err != nil {
		log.Fatalf("授权码索引回填失败: %v", err)
	}
	fmt.Printf("\n卡片 %d，完整 %d，修复 %d，冲突重试 %d，验证=%v，ready=%v\n",
		report.Cards, report.Complete, report.Repaired, report.Conflicts, report.Verified, report.Ready)
}

func newDB(ctx context.Context) *dynamodb.Client {
	opts := []func(*config.LoadOptions) error{config.WithRegion(envOr("AWS_REGION", "us-east-1"))}
	if endpoint := os.Getenv("DDB_ENDPOINT"); endpoint != "" {
		opts = append(opts, config.WithBaseEndpoint(endpoint),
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

func backfill(ctx context.Context, db *dynamodb.Client, table string, apply bool, out io.Writer) (*Report, error) {
	return backfillWithHook(ctx, db, table, apply, out, nil)
}

func backfillWithHook(ctx context.Context, db *dynamodb.Client, table string, apply bool, out io.Writer, beforeApply func(string) error) (*Report, error) {
	if apply {
		srv := &core.Server{}
		srv.AttachStore(db, table)
		if err := srv.ClearCardIndexReady(ctx); err != nil {
			return nil, fmt.Errorf("清除 ready: %w", err)
		}
	}
	cards, indexes, err := loadState(ctx, db, table)
	if err != nil {
		return nil, err
	}
	report := &Report{Cards: len(cards)}
	keys := make([]string, 0, len(cards))
	for key := range cards {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		snapshot := cards[key]
		if core.VerifyCardIndexRecords(snapshot.card, indexes[key]) == nil {
			report.Complete++
			fmt.Fprintf(out, "[完整] %s\n", maskKey(key))
			continue
		}
		fmt.Fprintf(out, "[%s] %s\n", map[bool]string{true: "修复", false: "计划"}[apply], maskKey(key))
		if !apply {
			continue
		}
		if beforeApply != nil {
			if err := beforeApply(key); err != nil {
				return nil, fmt.Errorf("回填前钩子 %s: %w", key, err)
			}
		}
		for attempt := 0; attempt < 5; attempt++ {
			applied, err := core.ApplyCardIndexSnapshot(ctx, db, table, snapshot.raw, snapshot.card, indexes[key])
			if err != nil {
				return nil, fmt.Errorf("修复 %s: %w", key, err)
			}
			if applied {
				report.Repaired++
				break
			}
			report.Conflicts++
			current, raw, found, err := core.LoadStoredCardIndexSource(ctx, db, table, key)
			if err != nil {
				return nil, fmt.Errorf("冲突后重读 %s: %w", key, err)
			}
			if !found {
				return nil, fmt.Errorf("冲突后卡片消失: %s", key)
			}
			_, refreshed, err := loadState(ctx, db, table)
			if err != nil {
				return nil, err
			}
			snapshot = cardSnapshot{card: current, raw: raw}
			indexes[key] = refreshed[key]
			if attempt == 4 {
				return nil, fmt.Errorf("修复 %s 连续冲突", key)
			}
		}
	}
	if !apply {
		return report, nil
	}

	verifiedCards, verifiedIndexes, err := loadState(ctx, db, table)
	if err != nil {
		return nil, err
	}
	for key, snapshot := range verifiedCards {
		if err := core.VerifyCardIndexRecords(snapshot.card, verifiedIndexes[key]); err != nil {
			return nil, fmt.Errorf("验证失败: %w", err)
		}
	}
	for key, records := range verifiedIndexes {
		if _, ok := verifiedCards[key]; !ok && len(records) > 0 {
			return nil, fmt.Errorf("验证失败: 授权码 %s 存在孤儿索引", key)
		}
	}
	report.Verified = true
	srv := &core.Server{}
	srv.AttachStore(db, table)
	if err := srv.SetCardIndexReady(ctx); err != nil {
		return nil, fmt.Errorf("设置 ready: %w", err)
	}
	report.Ready = true
	return report, nil
}

func loadState(ctx context.Context, db *dynamodb.Client, table string) (map[string]cardSnapshot, map[string][]core.CardIndexRecord, error) {
	cards := map[string]cardSnapshot{}
	indexes := map[string][]core.CardIndexRecord{}
	var start map[string]types.AttributeValue
	for {
		out, err := db.Scan(ctx, &dynamodb.ScanInput{
			TableName: aws.String(table), ConsistentRead: aws.Bool(true), ExclusiveStartKey: start,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("扫描 %s: %w", table, err)
		}
		for _, item := range out.Items {
			card, raw, ok, err := core.DecodeStoredCardIndexSource(item)
			if err != nil {
				return nil, nil, fmt.Errorf("解析授权码 value: %w", err)
			}
			if ok {
				cards[card.PK] = cardSnapshot{card: card, raw: raw}
				continue
			}
			record, ok, err := core.DecodeCardIndexRecord(item)
			if err != nil {
				return nil, nil, fmt.Errorf("解析授权码索引: %w", err)
			}
			if ok {
				indexes[record.CardKey] = append(indexes[record.CardKey], record)
			}
		}
		if len(out.LastEvaluatedKey) == 0 {
			return cards, indexes, nil
		}
		start = out.LastEvaluatedKey
	}
}

func maskKey(key string) string {
	if len(key) <= 8 {
		return "****"
	}
	return key[:4] + "..." + key[len(key)-4:]
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
