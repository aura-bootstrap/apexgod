// restoreexpiry 历史「解绑抹期」卡一次性核查/订正工具。
// 旧版解绑把 expires_at/activated_at 清零,换机重激活会白送整期;
// 现行语义为时长从首次绑定起算。本工具扫全表找 status=inactive &&
// unbind_count>0 && expires_at=0 的卡,按审计链最早 activate 时刻重建到期点。
//
// 默认 dry-run 只报告不写库;-apply 实际订正(可配 -key 只追缴单卡)。
//
//	TABLE_REDIMO=redimo AWS_REGION=ap-east-1 go run ./cmd/restoreexpiry            # 只读核查
//	TABLE_REDIMO=redimo AWS_REGION=ap-east-1 go run ./cmd/restoreexpiry -apply     # 全部订正
//	TABLE_REDIMO=redimo go run ./cmd/restoreexpiry -apply -key XXXX-...            # 单卡追缴
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"fengshen-slicer/billingserver/internal/core"
)

type report struct {
	Scanned    int
	Candidates int
	Restored   int
	NoAudit    int
}

func main() {
	apply := flag.Bool("apply", false, "实际写库订正(默认 dry-run 只读报告)")
	onlyKey := flag.String("key", "", "只处理该授权码(配合 -apply 做单卡追缴)")
	flag.Parse()
	ctx := context.Background()
	db := newDB(ctx)
	table := envOr("TABLE_REDIMO", "redimo")
	rep, err := run(ctx, db, table, *apply, *onlyKey, os.Stdout)
	if err != nil {
		log.Fatalf("restoreexpiry 失败: %v", err)
	}
	fmt.Printf("\n扫描 %d 张卡,命中 %d,订正 %d,审计缺激活记录跳过 %d\n",
		rep.Scanned, rep.Candidates, rep.Restored, rep.NoAudit)
}

func run(ctx context.Context, db *dynamodb.Client, table string, apply bool, onlyKey string, out io.Writer) (*report, error) {
	srv := &core.Server{}
	srv.AttachStore(db, table)
	keys, err := candidateKeys(ctx, db, table, onlyKey)
	if err != nil {
		return nil, err
	}
	rep := &report{Candidates: len(keys)}
	for _, key := range keys {
		rep.Scanned++
		if !apply {
			plan, ok, err := srv.PlanExpiryRestore(ctx, key)
			if err != nil {
				return nil, fmt.Errorf("计划 %s: %w", key, err)
			}
			switch {
			case !ok:
				fmt.Fprintf(out, "[跳过] %s(状态已变化,非候选)\n", key)
				rep.Candidates--
			case plan == nil:
				fmt.Fprintf(out, "[跳过] %s(审计链无 activate 记录,无法重建)\n", key)
				rep.NoAudit++
			default:
				fmt.Fprintf(out, "[计划] %s 首次绑定 %s,恢复到期 %s(剩余 %s)\n",
					key, fmtTS(plan.ActivatedAt), fmtTS(plan.ExpiresAt), remain(plan.ExpiresAt))
			}
			continue
		}
		plan, ok, err := srv.ApplyExpiryRestore(ctx, key, "restoreexpiry")
		if err != nil {
			return nil, fmt.Errorf("订正 %s: %w", key, err)
		}
		if !ok {
			fmt.Fprintf(out, "[跳过] %s(并发变化,非候选)\n", key)
			continue
		}
		if plan == nil {
			fmt.Fprintf(out, "[跳过] %s(审计链无 activate 记录)\n", key)
			rep.NoAudit++
			continue
		}
		rep.Restored++
		fmt.Fprintf(out, "[订正] %s 首次绑定 %s,到期 %s\n", key, fmtTS(plan.ActivatedAt), fmtTS(plan.ExpiresAt))
	}
	return rep, nil
}

// candidateKeys 全表 Scan 找抹期卡(pk 前缀 card: + JSON 三条件);onlyKey 非空时直读单卡。
func candidateKeys(ctx context.Context, db *dynamodb.Client, table, onlyKey string) ([]string, error) {
	match := func(c *core.Card) bool {
		return c.Status == core.StatusInactive && c.UnbindCount > 0 && c.ExpiresAt == 0
	}
	if onlyKey != "" {
		c, _, found, err := core.LoadStoredCardIndexSource(ctx, db, table, onlyKey)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, fmt.Errorf("授权码不存在: %s", onlyKey)
		}
		if !match(c) {
			return nil, fmt.Errorf("授权码 %s 非抹期候选(status=%s unbind=%d expires_at=%d)",
				onlyKey, c.Status, c.UnbindCount, c.ExpiresAt)
		}
		return []string{onlyKey}, nil
	}
	var keys []string
	var start map[string]types.AttributeValue
	for {
		out, err := db.Scan(ctx, &dynamodb.ScanInput{
			TableName: aws.String(table), ConsistentRead: aws.Bool(true), ExclusiveStartKey: start,
		})
		if err != nil {
			return nil, fmt.Errorf("扫描 %s: %w", table, err)
		}
		for _, item := range out.Items {
			c, _, ok, err := core.DecodeStoredCardIndexSource(item)
			if err != nil {
				return nil, fmt.Errorf("解析卡行: %w", err)
			}
			if ok && match(c) {
				keys = append(keys, c.PK)
			}
		}
		if len(out.LastEvaluatedKey) == 0 {
			break
		}
		start = out.LastEvaluatedKey
	}
	sort.Strings(keys)
	return keys, nil
}

func fmtTS(sec int64) string {
	return time.Unix(sec, 0).Format("2006-01-02 15:04:05")
}

func remain(expiresAt int64) string {
	d := time.Until(time.Unix(expiresAt, 0))
	if d <= 0 {
		return "已过期"
	}
	return fmt.Sprintf("%.1f 天", d.Hours()/24)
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

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
