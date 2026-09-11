// 列表投影集成测试(DDB Local):胖行的详情字段不被 ListCards 取回,
// Scan(无筛选)与 GSI(status 筛选)两路一致;详情 GetCard 仍全行读。
package core_test

import (
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"fengshen-slicer/cardserver/internal/core"
	"fengshen-slicer/cardserver/internal/testutil"
)

func TestListCardsProjectionSlimsRows(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)

	// 模拟绑定后的胖行:设备公钥/指纹/param_key 密文等列表不该取的字段
	fat := strings.Repeat("A", 100*1024) // 单字段 100KB(UpdateItem 上限 400KB),复刻线上胖卡行体量
	fps, err := attributevalue.Marshal([]core.HardwareFingerprint{
		{Type: "disk", Hash: strings.Repeat("ab", 32)},
		{Type: "mac", Hash: strings.Repeat("cd", 32)},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.DB.UpdateItem(ctx(), &dynamodb.UpdateItemInput{
		TableName: aws.String(s.TableCards),
		Key:       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: key}},
		UpdateExpression: aws.String("SET device_public_key = :dpk, hardware_fingerprints = :fps, " +
			"param_key_enc = :pke, machine_hash = :mh"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":dpk": &types.AttributeValueMemberS{Value: fat},
			":fps": fps,
			":pke": &types.AttributeValueMemberS{Value: fat},
			":mh":  &types.AttributeValueMemberS{Value: strings.Repeat("ef", 32)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Scan(无筛选)与 GSI(status)两路:投影字段保留,详情字段一律不回
	for _, f := range []core.CardFilter{{Limit: 50}, {Status: core.StatusInactive, Limit: 50}} {
		list, err := s.ListCards(ctx(), f)
		if err != nil {
			t.Fatalf("filter %+v: %v", f, err)
		}
		if len(list.Cards) != 1 {
			t.Fatalf("filter %+v 应命中 1 张,得 %d", f, len(list.Cards))
		}
		c := list.Cards[0]
		if c.PK != key || c.MachineHash == "" || c.Batch != "b1" || c.ValidDays != 30 {
			t.Fatalf("filter %+v 投影字段缺失: %+v", f, c)
		}
		if c.DevicePublicKey != "" || c.ParamKeyEnc != "" || len(c.HardwareFingerprints) != 0 {
			t.Fatalf("filter %+v 详情字段不应被列表取回: dpk=%dB pke=%dB fps=%d",
				f, len(c.DevicePublicKey), len(c.ParamKeyEnc), len(c.HardwareFingerprints))
		}
	}

	// 详情路径不受影响:全行读仍拿得到胖字段
	c, err := s.GetCard(ctx(), key)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.DevicePublicKey) != len(fat) || len(c.ParamKeyEnc) != len(fat) || len(c.HardwareFingerprints) != 2 {
		t.Fatalf("GetCard 应全行读: dpk=%dB pke=%dB fps=%d",
			len(c.DevicePublicKey), len(c.ParamKeyEnc), len(c.HardwareFingerprints))
	}
}
