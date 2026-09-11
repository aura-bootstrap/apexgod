package core

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// fakePages 把存储页边界(1MB)做成假分页源:每页给 pks,非末页回 LastEvaluatedKey。
func fakePages(t *testing.T, pages [][]string) (pageFetch, *int) {
	t.Helper()
	calls := new(int)
	return func(ctx context.Context, cursor string) ([]map[string]types.AttributeValue, map[string]types.AttributeValue, error) {
		i := *calls
		*calls++
		if i >= len(pages) {
			t.Fatalf("fetch 第 %d 次调用超出页数 %d", i+1, len(pages))
		}
		var items []map[string]types.AttributeValue
		for _, pk := range pages[i] {
			av, err := attributevalue.MarshalMap(&Card{PK: pk, Gen: 1, ValidDays: 30, CreatedAt: int64(100 + i)})
			if err != nil {
				t.Fatal(err)
			}
			items = append(items, av)
		}
		var last map[string]types.AttributeValue
		if i < len(pages)-1 {
			last = map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: pages[i][len(pages[i])-1]}}
		}
		return items, last, nil
	}, calls
}

// 1MB 存储页把数据切成 3/3/2:旧实现第一页只得 3 张漏到 UI,limit 大于总量时循环读到表尾,一次返回全部 8 张。
func TestListPagedFillsAcrossStoragePages(t *testing.T) {
	s := &Server{}
	fetch, calls := fakePages(t, [][]string{{"k1", "k2", "k3"}, {"k4", "k5", "k6"}, {"k7", "k8"}})
	out, err := s.listPaged(context.Background(), CardFilter{Limit: 50}, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Cards) != 8 {
		t.Fatalf("应跨存储页攒满 8 张,实得 %d", len(out.Cards))
	}
	if out.NextCursor != "" {
		t.Fatalf("已读表尾不应有游标: %q", out.NextCursor)
	}
	if *calls != 3 {
		t.Fatalf("应读 3 个存储页,实读 %d", *calls)
	}
}

// 攒够 limit 即停:本页元素全消费,游标对齐存储页边界,返回条数允许略超 limit。
func TestListPagedStopsAtLimitWithCursor(t *testing.T) {
	s := &Server{}
	fetch, calls := fakePages(t, [][]string{{"k1", "k2", "k3"}, {"k4"}})
	out, err := s.listPaged(context.Background(), CardFilter{Limit: 2}, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Cards) != 3 {
		t.Fatalf("本页 3 张应全返回(略超 limit),实得 %d", len(out.Cards))
	}
	if out.NextCursor == "" {
		t.Fatal("尚有未读页应有游标")
	}
	if *calls != 1 {
		t.Fatalf("攒够即停,应只读 1 页,实读 %d", *calls)
	}
}

// 后置过滤剔除后不够 limit 时继续读下一存储页,直到攒够或表尾。
func TestListPagedPostFilterKeepsFilling(t *testing.T) {
	s := &Server{}
	fetch, _ := fakePages(t, [][]string{{"a1", "b1"}, {"a2", "b2"}, {"a3"}})
	out, err := s.listPaged(context.Background(), CardFilter{Limit: 3, KeyPrefix: "a"}, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Cards) != 3 {
		t.Fatalf("应跨页攒齐全部 a 前缀 3 张,实得 %d", len(out.Cards))
	}
	if out.NextCursor != "" {
		t.Fatalf("已读表尾不应有游标: %q", out.NextCursor)
	}
}
