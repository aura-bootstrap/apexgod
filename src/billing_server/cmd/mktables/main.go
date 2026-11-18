// mktables 本地开发辅助:在 FENGSHEN_SLICER_RUNTIME=test 选中的本地 DDB 建单表
// (pk(B)+sk(B),无 GSI/LSI,TTL on exp),已存在则跳过,幂等。表名与 endpoint 取自 profile。
// 用法:FENGSHEN_SLICER_RUNTIME=test go run ./cmd/mktables
package main

import (
	"context"
	"errors"
	"log"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"fengshen-slicer/billingserver/internal/runtime"
)

func main() {
	ctx := context.Background()
	profile, err := runtime.Load()
	if err != nil {
		log.Fatal(err)
	}
	if !profile.Local() {
		log.Fatalf("mktables 只用于本地 DDB,请设 %s=test", runtime.EnvironmentVariable)
	}
	cfg, err := config.LoadDefaultConfig(ctx, profile.DynamoOptions()...)
	if err != nil {
		log.Fatal(err)
	}
	db := dynamodb.NewFromConfig(cfg)

	table := profile.Table
	_, err = db.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(table),
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeB},
			{AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeB},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String("sk"), KeyType: types.KeyTypeRange},
		},
		// 预置 25/25,与 template.yaml 阶段二同步:恰好吃满 DDB 永久免费额度。
		BillingMode:           types.BillingModeProvisioned,
		ProvisionedThroughput: &types.ProvisionedThroughput{ReadCapacityUnits: aws.Int64(25), WriteCapacityUnits: aws.Int64(25)},
	})
	if err != nil && !inUse(err) {
		log.Fatalf("建 redimo 表: %v", err)
	}
	ttl := true
	if _, err = db.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
		TableName: aws.String(table),
		TimeToLiveSpecification: &types.TimeToLiveSpecification{
			AttributeName: aws.String("exp"), Enabled: &ttl,
		},
	}); err != nil && !strings.Contains(err.Error(), "already enabled") {
		log.Fatalf("开 TTL: %v", err)
	}
	log.Printf("就绪: %s @ %s", table, profile.EndpointURL)
}

func inUse(err error) bool {
	var r *types.ResourceInUseException
	return errors.As(err, &r)
}
