package core

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go/middleware"
)

type operationRecorder struct {
	mu    sync.Mutex
	names []string
}

func (r *operationRecorder) middleware(stack *middleware.Stack) error {
	return stack.Initialize.Add(middleware.InitializeMiddlewareFunc(
		"card-list-operation-recorder",
		func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
			r.mu.Lock()
			r.names = append(r.names, middleware.GetOperationName(ctx))
			r.mu.Unlock()
			return next.HandleInitialize(ctx, in)
		},
	), middleware.Before)
}

func (r *operationRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names = nil
}

func (r *operationRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.names...)
}

func (r *operationRecorder) count(name string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, got := range r.names {
		if got == name {
			n++
		}
	}
	return n
}

func newRecordedListServer(t *testing.T) (*Server, *operationRecorder) {
	t.Helper()
	ep := os.Getenv("DDB_ENDPOINT")
	if ep == "" {
		t.Skip("DDB_ENDPOINT 未设置(需要 DynamoDB Local 容器)")
	}
	recorder := &operationRecorder{}
	cfg, err := config.LoadDefaultConfig(context.Background(),
		config.WithRegion("us-east-1"),
		config.WithBaseEndpoint(ep),
		config.WithCredentialsProvider(aws.CredentialsProviderFunc(
			func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{AccessKeyID: "x", SecretAccessKey: "x"}, nil
			})),
		config.WithAPIOptions([]func(*middleware.Stack) error{recorder.middleware}),
	)
	if err != nil {
		t.Fatal(err)
	}
	db := dynamodb.NewFromConfig(cfg)
	table := "test_card_index_regression_" + itoa(time.Now().UnixNano())
	if _, err := db.CreateTable(context.Background(), &dynamodb.CreateTableInput{
		TableName: aws.String(table),
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeB},
			{AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeB},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String("sk"), KeyType: types.KeyTypeRange},
		},
		BillingMode: types.BillingModePayPerRequest,
	}); err != nil {
		t.Fatalf("建回归测试表: %v", err)
	}
	s := &Server{Now: time.Now}
	s.AttachStore(db, table)
	if err := s.SetCardIndexReady(context.Background()); err != nil {
		t.Fatalf("设置授权码索引 ready: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = db.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(table)})
	})
	return s, recorder
}

func seedListCards(t *testing.T, s *Server, count int) {
	t.Helper()
	for i := 0; i < count; i++ {
		key := fmt.Sprintf("TEST-%04d-0000-0000", i)
		created, err := s.store.createCard(context.Background(), &Card{
			PK: key, Status: StatusInactive, Batch: "other", ValidDays: 30,
			CreatedAt: 1700000000 + int64(i),
		})
		if err != nil || !created {
			t.Fatalf("seed card %s: created=%v err=%v", key, created, err)
		}
	}
}

func setCardBatch(t *testing.T, s *Server, key, batch string) {
	t.Helper()
	bareKey := strings.TrimPrefix(key, keyCard)
	card, err := s.store.getCard(context.Background(), bareKey)
	if err != nil || card == nil {
		t.Fatalf("read card %s: card=%v err=%v", bareKey, card, err)
	}
	ok, err := s.store.casCard(context.Background(), card, func(next *Card) {
		next.Batch = batch
	})
	if err != nil || !ok {
		t.Fatalf("set card batch %s: ok=%v err=%v", bareKey, ok, err)
	}
}

func TestListCardsFindsMatchBeyondEightStoragePagesWithoutScan(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	seedListCards(t, s, 32)

	var start map[string]types.AttributeValue
	target := ""
	for page := 1; page <= 128; page++ {
		keys, last, err := s.store.scanKeysPage(context.Background(), keyCard, start, 1)
		if err != nil {
			t.Fatal(err)
		}
		if page > 8 && len(keys) > 0 {
			target = keys[0]
			break
		}
		if len(last) == 0 {
			break
		}
		start = last
	}
	if target == "" {
		t.Fatal("未找到位于第 8 个物理扫描页之后的卡")
	}
	setCardBatch(t, s, target, "target")
	target = strings.TrimPrefix(target, keyCard)

	recorder.reset()
	page, err := s.ListCards(context.Background(), CardFilter{Batch: "target", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Cards) != 1 || page.Cards[0].PK != target || recorder.count("Scan") != 0 || recorder.count("Query") == 0 {
		t.Fatalf("索引查询应找到后方目标且只走 Query: target=%s cards=%v operations=%v", target, page.Cards, recorder.snapshot())
	}
}

func TestListCardsNeverReturnsMoreThanLimit(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	seedListCards(t, s, 48)

	const limit = 4
	var start map[string]types.AttributeValue
	prior := make([]string, 0, limit-1)
	crossing := []string(nil)
	for page := 1; page <= 128; page++ {
		keys, last, err := s.store.scanKeysPage(context.Background(), keyCard, start, limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(prior) >= limit-1 && len(keys) >= 2 {
			crossing = keys[:2]
			break
		}
		for _, key := range keys {
			if len(prior) < limit-1 {
				prior = append(prior, key)
			}
		}
		if len(last) == 0 {
			break
		}
		start = last
	}
	if len(prior) != limit-1 || len(crossing) != 2 {
		t.Fatalf("无法构造跨扫描页超限数据: prior=%v crossing=%v", prior, crossing)
	}
	for _, key := range append(prior, crossing...) {
		setCardBatch(t, s, key, "overflow")
	}

	recorder.reset()
	page, err := s.ListCards(context.Background(), CardFilter{Batch: "overflow", Limit: limit})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Cards) > limit || recorder.count("Scan") != 0 || recorder.count("Query") == 0 {
		t.Fatalf("索引分页不得超过 limit 且只走 Query: limit=%d got=%d operations=%v", limit, len(page.Cards), recorder.snapshot())
	}
}

func TestListCardsDateRangeAndMachineAliasDedupUseQuery(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	cards := []*Card{
		{PK: "RANGE-0000-0000-0001", Status: StatusBound, Batch: "range", CreatedAt: 99},
		{PK: "RANGE-0000-0000-0002", Status: StatusBound, Batch: "range", CreatedAt: 100},
		{PK: "RANGE-0000-0000-0003", Status: StatusBound, Batch: "range", CreatedAt: 150},
		{PK: "RANGE-0000-0000-0004", Status: StatusBound, Batch: "range", CreatedAt: 200},
		{PK: "RANGE-0000-0000-0005", Status: StatusBound, Batch: "range", CreatedAt: 201},
	}
	for _, card := range cards {
		if created, err := s.store.createCard(context.Background(), card); err != nil || !created {
			t.Fatalf("创建 %s: created=%v err=%v", card.PK, created, err)
		}
	}
	alias := &Card{
		PK: "ALIAS-0000-0000-0001", Status: StatusBound, Batch: "alias", CreatedAt: 175,
		DeviceID: "ABCD111122223333", MachineHash: "ABCD999988887777",
	}
	if created, err := s.store.createCard(context.Background(), alias); err != nil || !created {
		t.Fatalf("创建双别名卡: created=%v err=%v", created, err)
	}

	recorder.reset()
	page, err := s.ListCards(context.Background(), CardFilter{Status: StatusBound, Batch: "range", From: 100, To: 200, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(page.Cards))
	for i := range page.Cards {
		got[i] = page.Cards[i].PK
	}
	want := []string{"RANGE-0000-0000-0004", "RANGE-0000-0000-0003", "RANGE-0000-0000-0002"}
	if fmt.Sprint(got) != fmt.Sprint(want) || recorder.count("Query") == 0 || recorder.count("Scan") != 0 {
		t.Fatalf("日期索引查询错误: got=%v want=%v operations=%v", got, want, recorder.snapshot())
	}

	recorder.reset()
	page, err = s.ListCards(context.Background(), CardFilter{Machine: "ABCD", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Cards) != 1 || page.Cards[0].PK != alias.PK || recorder.count("Query") == 0 || recorder.count("Scan") != 0 {
		t.Fatalf("机器双别名应去重且只走 Query: cards=%v operations=%v", page.Cards, recorder.snapshot())
	}
}

func TestListCardsStableFullPagesAndCursorBinding(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	cards := []*Card{
		{PK: "PAGE-0000-0000-0003", Status: StatusInactive, Batch: "page", CreatedAt: 300},
		{PK: "PAGE-0000-0000-0001", Status: StatusInactive, Batch: "page", CreatedAt: 300},
		{PK: "PAGE-0000-0000-0002", Status: StatusInactive, Batch: "page", CreatedAt: 300},
		{PK: "PAGE-0000-0000-0004", Status: StatusInactive, Batch: "page", CreatedAt: 200},
		{PK: "PAGE-0000-0000-0005", Status: StatusInactive, Batch: "page", CreatedAt: 100},
	}
	for _, card := range cards {
		if created, err := s.store.createCard(context.Background(), card); err != nil || !created {
			t.Fatalf("创建 %s: created=%v err=%v", card.PK, created, err)
		}
	}
	filter := CardFilter{Batch: "page", Limit: 2}
	var got []string
	var firstCursor string
	for pageNo, wantSize := range []int{2, 2, 1} {
		recorder.reset()
		page, err := s.ListCards(context.Background(), filter)
		if err != nil {
			t.Fatalf("第 %d 页: %v", pageNo+1, err)
		}
		if len(page.Cards) != wantSize || recorder.count("Query") == 0 || recorder.count("Scan") != 0 {
			t.Fatalf("第 %d 页容量/操作错误: cards=%v operations=%v", pageNo+1, page.Cards, recorder.snapshot())
		}
		for _, card := range page.Cards {
			got = append(got, card.PK)
		}
		if pageNo == 0 {
			firstCursor = page.NextCursor
		}
		filter.Cursor = page.NextCursor
	}
	want := []string{
		"PAGE-0000-0000-0001", "PAGE-0000-0000-0002", "PAGE-0000-0000-0003",
		"PAGE-0000-0000-0004", "PAGE-0000-0000-0005",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) || filter.Cursor != "" {
		t.Fatalf("稳定分页不符: got=%v want=%v final_cursor=%q", got, want, filter.Cursor)
	}
	if _, err := s.ListCards(context.Background(), CardFilter{Batch: "other", Limit: 2, Cursor: firstCursor}); err == nil {
		t.Fatal("跨筛选游标应拒绝")
	}
}

func TestListCardsRejectsInvalidFiltersBeforeIndexAccess(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	tests := []struct {
		name    string
		filter  CardFilter
		message string
	}{
		{name: "unknown-status", filter: CardFilter{Status: "expired"}, message: "授权码状态筛选值非法"},
		{name: "short-key-prefix", filter: CardFilter{KeyPrefix: "ABC"}, message: "授权码前缀至少输入 4 位"},
		{name: "short-normalized-machine-prefix", filter: CardFilter{Machine: "A-B C"}, message: "机器码前缀至少输入 4 位"},
		{name: "status-and-from", filter: CardFilter{Status: StatusBound, From: 1}, message: "状态与时间不可单独组合查询"},
		{name: "status-and-to", filter: CardFilter{Status: StatusInactive, To: 2}, message: "状态与时间不可单独组合查询"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			recorder.reset()
			_, err := s.ListCards(context.Background(), tc.filter)
			coded, ok := err.(*codedError)
			if !ok || coded.code != CodeBadRequest || !strings.Contains(coded.msg, tc.message) || len(recorder.snapshot()) != 0 {
				t.Fatalf("非法筛选应在任何数据库访问前拒绝: err=%v operations=%v", err, recorder.snapshot())
			}
		})
	}
}

func TestListCardsAllowsFourCharacterPrefixesAndLocatedStatusDate(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	cards := []*Card{
		{PK: "ABCD-0000-0000-0001", Status: StatusBound, Batch: "located", DeviceID: "A1B2C3D4", CreatedAt: 100},
		{PK: "WXYZ-0000-0000-0002", Status: StatusBound, Batch: "located", CreatedAt: 200},
	}
	for _, card := range cards {
		if created, err := s.store.createCard(context.Background(), card); err != nil || !created {
			t.Fatalf("创建 %s: created=%v err=%v", card.PK, created, err)
		}
	}
	for _, filter := range []CardFilter{
		{KeyPrefix: "ABCD", Limit: 50},
		{Machine: "A1-B2", Limit: 50},
		{Status: StatusBound, From: 1, Batch: "located", Limit: 50},
	} {
		recorder.reset()
		page, err := s.ListCards(context.Background(), filter)
		if err != nil || len(page.Cards) == 0 || recorder.count("Query") == 0 || recorder.count("Scan") != 0 {
			t.Fatalf("合法筛选应只用 Query: filter=%+v page=%v err=%v operations=%v", filter, page, err, recorder.snapshot())
		}
	}
}

func TestListCardsPropertyMatchesFilterTruthWithoutScan(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	rng := rand.New(rand.NewSource(20260914))
	statuses := []string{StatusInactive, StatusBound, StatusBanned}
	batches := []string{"alpha", "beta", "渠道"}
	cards := make([]Card, 72)
	for i := range cards {
		prefix := []string{"AAAA", "BBBB", "CCCC"}[i%3]
		machine := fmt.Sprintf("%04X%012X", i%6, i)
		cards[i] = Card{
			PK:     fmt.Sprintf("%s-%04d-0000-0000", prefix, i),
			Status: statuses[i%len(statuses)], Batch: batches[(i/2)%len(batches)],
			CreatedAt: 1700000000 + int64(i%9),
		}
		if i%4 != 0 {
			cards[i].DeviceID = machine
		}
		if i%5 != 0 {
			cards[i].MachineHash = machine
		}
		card := cards[i]
		if created, err := s.store.createCard(context.Background(), &card); err != nil || !created {
			t.Fatalf("创建属性测试卡 %s: created=%v err=%v", card.PK, created, err)
		}
	}

	filters := []CardFilter{
		{},
		{Status: StatusBound},
		{Batch: "alpha"},
		{Status: StatusBanned, Batch: "beta"},
		{KeyPrefix: "AAAA"},
		{Machine: "0001"},
		{From: 1700000003, To: 1700000007},
		{Status: StatusInactive, Batch: "渠道", From: 1700000001, To: 1700000008},
	}
	for i := 0; i < 32; i++ {
		filter := CardFilter{}
		if rng.Intn(2) == 1 {
			filter.Status = statuses[rng.Intn(len(statuses))]
		}
		if rng.Intn(2) == 1 {
			filter.Batch = batches[rng.Intn(len(batches))]
		}
		if rng.Intn(3) == 1 {
			filter.KeyPrefix = []string{"AAAA", "BBBB", "CCCC"}[rng.Intn(3)]
		}
		if filter.KeyPrefix == "" && rng.Intn(3) == 1 {
			filter.Machine = fmt.Sprintf("%04X", rng.Intn(6))
		}
		if rng.Intn(2) == 1 {
			filter.From = 1700000000 + int64(rng.Intn(7))
		}
		if rng.Intn(2) == 1 {
			filter.To = 1700000002 + int64(rng.Intn(7))
		}
		if filter.From > 0 && filter.To > 0 && filter.From > filter.To {
			filter.From, filter.To = filter.To, filter.From
		}
		if filter.Status != "" && (filter.From > 0 || filter.To > 0) && filter.Batch == "" && filter.KeyPrefix == "" && filter.Machine == "" {
			filter.Batch = batches[rng.Intn(len(batches))]
		}
		filters = append(filters, filter)
	}

	for i, base := range filters {
		filter := base
		filter.Limit = 1 + rng.Intn(200)
		wantCards := make([]Card, 0, len(cards))
		for j := range cards {
			if !filter.skip(&cards[j]) {
				wantCards = append(wantCards, cards[j])
			}
		}
		sort.Slice(wantCards, func(i, j int) bool {
			if wantCards[i].CreatedAt != wantCards[j].CreatedAt {
				return wantCards[i].CreatedAt > wantCards[j].CreatedAt
			}
			return wantCards[i].PK < wantCards[j].PK
		})
		want := make([]string, len(wantCards))
		for j := range wantCards {
			want[j] = wantCards[j].PK
		}

		var got []string
		seen := map[string]bool{}
		for pageNo := 0; ; pageNo++ {
			recorder.reset()
			page, err := s.ListCards(context.Background(), filter)
			if err != nil {
				t.Fatalf("case=%d page=%d filter=%+v: %v", i, pageNo+1, base, err)
			}
			if recorder.count("Scan") != 0 || recorder.count("Query") == 0 {
				t.Fatalf("case=%d page=%d 应只用 Query: operations=%v", i, pageNo+1, recorder.snapshot())
			}
			if page.NextCursor != "" && len(page.Cards) != filter.Limit {
				t.Fatalf("case=%d 非末页未铺满: limit=%d got=%d", i, filter.Limit, len(page.Cards))
			}
			if strings.ContainsAny(page.NextCursor, "+/=") {
				t.Fatalf("case=%d 游标不是 URL-safe 无填充编码: %q", i, page.NextCursor)
			}
			for _, card := range page.Cards {
				if seen[card.PK] {
					t.Fatalf("case=%d 跨页重复授权码 %s", i, card.PK)
				}
				seen[card.PK] = true
				got = append(got, card.PK)
			}
			if page.NextCursor == "" {
				break
			}
			filter.Cursor = page.NextCursor
			if pageNo > len(cards) {
				t.Fatalf("case=%d 游标未收敛", i)
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("case=%d filter=%+v 分页并集不等于真值: got=%v want=%v", i, base, got, want)
		}
	}
}

func TestListCardsRejectsUnreadyIndexWithoutScanFallback(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	_, err := s.store.ddb.DeleteItem(context.Background(), &dynamodb.DeleteItemInput{
		TableName: aws.String(s.store.tableName),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberB{Value: []byte(cardIndexReadyPK)},
			"sk": &types.AttributeValueMemberB{Value: []byte(cardIndexReadySK)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	recorder.reset()
	_, err = s.ListCards(context.Background(), CardFilter{Limit: 50})
	coded, ok := err.(*codedError)
	if !ok || coded.code != CodeServerBusy || recorder.count("Scan") != 0 || recorder.count("Query") != 0 {
		t.Fatalf("未 ready 应明确拒绝且不回退: err=%v operations=%v", err, recorder.snapshot())
	}
}
