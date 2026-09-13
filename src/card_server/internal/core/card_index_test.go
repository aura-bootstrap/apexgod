package core

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func TestCardIndexPartitionEncodingIsUnambiguous(t *testing.T) {
	cases := []struct {
		values []string
	}{
		{[]string{"a:b", "c"}},
		{[]string{"a", "b:c"}},
		{[]string{"中文批次", "bound"}},
		{[]string{"", "inactive"}},
	}
	seen := map[string]struct{}{}
	for _, tc := range cases {
		got := cardIndexPartition(cardIndexStatusBatch, tc.values...)
		if _, ok := seen[got]; ok {
			t.Fatalf("索引分区编码碰撞: values=%q key=%q", tc.values, got)
		}
		seen[got] = struct{}{}
		if !strings.HasPrefix(got, cardIndexNS+string(cardIndexStatusBatch)+":") {
			t.Fatalf("索引分区命名空间错误: %q", got)
		}
	}
}

func TestCardTimeSortKeyOrdersNewestThenCardKey(t *testing.T) {
	type row struct {
		created int64
		key     string
	}
	rows := []row{
		{created: 100, key: "BBBB-0000-0000-0000"},
		{created: 101, key: "ZZZZ-0000-0000-0000"},
		{created: 100, key: "AAAA-0000-0000-0000"},
	}
	sort.Slice(rows, func(i, j int) bool {
		return cardTimeSortKey(rows[i].created, rows[i].key) < cardTimeSortKey(rows[j].created, rows[j].key)
	})
	want := []row{
		{created: 101, key: "ZZZZ-0000-0000-0000"},
		{created: 100, key: "AAAA-0000-0000-0000"},
		{created: 100, key: "BBBB-0000-0000-0000"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("时间索引排序错误: got=%v want=%v", rows, want)
	}
}

func TestCardIndexEntriesCoverFamiliesAndDeduplicateMachines(t *testing.T) {
	machine := strings.Repeat("A1B2C3D4", 8)
	card := &Card{
		PK: "ABCD-EFGH-JKLM-NPQR", Status: StatusBound, Batch: "渠道:华南",
		MachineHash: strings.ToLower(machine), DeviceID: machine, CreatedAt: 1700000000,
		DevicePublicKey: "secret-public-key", ParamKeyEnc: "secret-ciphertext",
		HardwareFingerprints: []HardwareFingerprint{{Type: "disk", Hash: "secret-hash"}},
	}
	entries := cardIndexEntries(card)
	counts := map[cardIndexFamily]int{}
	for _, entry := range entries {
		counts[entry.Family]++
		item := cardIndexItem(entry)
		body, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{card.ParamKeyEnc, card.DevicePublicKey, "secret-hash"} {
			if strings.Contains(string(body), secret) {
				t.Fatalf("索引项泄露敏感字段 %q: %s", secret, body)
			}
		}
	}
	want := map[cardIndexFamily]int{
		cardIndexAll: 1, cardIndexStatus: 1, cardIndexBatch: 1,
		cardIndexStatusBatch: 1, cardIndexKey: 1, cardIndexMachine: 1,
	}
	if !reflect.DeepEqual(counts, want) {
		t.Fatalf("索引族不完整或机器别名未去重: got=%v want=%v entries=%v", counts, want, entries)
	}

	card.DeviceID = strings.Repeat("F0E1D2C3", 8)
	entries = cardIndexEntries(card)
	counts = map[cardIndexFamily]int{}
	for _, entry := range entries {
		counts[entry.Family]++
	}
	if counts[cardIndexMachine] != 2 {
		t.Fatalf("不同 device_id/machine_hash 应各有一条机器索引: %v", entries)
	}
}

func TestCardIndexEntriesAreDeterministicAcrossStatuses(t *testing.T) {
	for _, status := range []string{StatusInactive, StatusBound, StatusBanned} {
		card := &Card{PK: "ABCD-EFGH-JKLM-NPQR", Status: status, Batch: "7", CreatedAt: 42}
		first := cardIndexEntries(card)
		second := cardIndexEntries(card)
		if !reflect.DeepEqual(first, second) {
			t.Fatalf("status=%s 索引项不确定: first=%v second=%v", status, first, second)
		}
		if len(first) != 5 {
			t.Fatalf("status=%s 未绑定卡应恰有五族索引: %v", status, first)
		}
	}
}

func TestCardIndexReadyRoundTrip(t *testing.T) {
	st := newTestStore(t)
	ready, err := st.cardIndexReady(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ready {
		t.Fatal("新表不应默认 ready")
	}
	if err := st.setCardIndexReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	ready, err = st.cardIndexReady(context.Background())
	if err != nil || !ready {
		t.Fatalf("ready 标记 round-trip 失败: ready=%v err=%v", ready, err)
	}
}

func TestPlanCardIndexQueryPriorityAndDateBounds(t *testing.T) {
	cases := []struct {
		name   string
		filter CardFilter
		family cardIndexFamily
		prefix string
	}{
		{"key", CardFilter{KeyPrefix: "ABCD", Machine: "AAAA", Status: StatusBound, Batch: "b"}, cardIndexKey, "ABCD"},
		{"machine", CardFilter{Machine: "aa-aa", Status: StatusBound, Batch: "b"}, cardIndexMachine, "AAAA"},
		{"status-batch", CardFilter{Status: StatusBound, Batch: "b"}, cardIndexStatusBatch, ""},
		{"batch", CardFilter{Batch: "b"}, cardIndexBatch, ""},
		{"status", CardFilter{Status: StatusBound}, cardIndexStatus, ""},
		{"all", CardFilter{}, cardIndexAll, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query, valid := planCardIndexQuery(tc.filter)
			if !valid || query.Family != tc.family || query.Prefix != tc.prefix {
				t.Fatalf("计划错误: query=%+v valid=%v", query, valid)
			}
		})
	}
	query, valid := planCardIndexQuery(CardFilter{Status: StatusBound, From: 100, To: 200})
	if !valid || query.Lower == nil || query.Upper == nil || strings.Compare(string(query.Lower), string(query.Upper)) > 0 {
		t.Fatalf("日期范围未下推为有效反向排序键边界: %+v valid=%v", query, valid)
	}
	if _, valid := planCardIndexQuery(CardFilter{From: 200, To: 100}); valid {
		t.Fatal("from>to 应直接产生空结果")
	}
}

func cardIndexItemExists(t *testing.T, st *store, entry cardIndexEntry) bool {
	t.Helper()
	out, err := st.ddb.GetItem(context.Background(), &dynamodb.GetItemInput{
		TableName: aws.String(st.tableName), ConsistentRead: aws.Bool(true), Key: cardIndexDynamoKey(entry),
	})
	if err != nil {
		t.Fatal(err)
	}
	return len(out.Item) > 0
}

func assertCardIndexes(t *testing.T, st *store, previous, current *Card) {
	t.Helper()
	want := map[string]cardIndexEntry{}
	for _, entry := range cardIndexEntries(current) {
		want[cardIndexEntryID(entry)] = entry
	}
	check := map[string]cardIndexEntry{}
	if previous != nil {
		for _, entry := range cardIndexEntries(previous) {
			check[cardIndexEntryID(entry)] = entry
		}
	}
	for id, entry := range want {
		check[id] = entry
	}
	for id, entry := range check {
		if got := cardIndexItemExists(t, st, entry); got != (want[id].PK != "") {
			t.Fatalf("索引存在性错误: id=%q got=%v want=%v previous=%+v current=%+v", id, got, want[id].PK != "", previous, current)
		}
	}
}

func TestCreateCardWritesValueMetaAndIndexesAtomically(t *testing.T) {
	st := newTestStore(t)
	card := sampleCard("EZEY-1000-0000-0001")
	card.MachineHash = strings.Repeat("A1B2C3D4", 8)
	created, err := st.createCard(context.Background(), card)
	if err != nil || !created {
		t.Fatalf("首次创建失败: created=%v err=%v", created, err)
	}
	got, err := st.getCard(context.Background(), card.PK)
	if err != nil || !reflect.DeepEqual(got, card) {
		t.Fatalf("主值回读不符: got=%+v want=%+v err=%v", got, card, err)
	}
	meta, err := st.ddb.GetItem(context.Background(), &dynamodb.GetItemInput{
		TableName: aws.String(st.tableName), ConsistentRead: aws.Bool(true), Key: cardMetaKey(card.PK),
	})
	if err != nil {
		t.Fatal(err)
	}
	if typ, ok := meta.Item["t"].(*ddbtypes.AttributeValueMemberS); !ok || typ.Value != "str" {
		t.Fatalf("Redimo meta 类型不符: %v", meta.Item)
	}
	assertCardIndexes(t, st, nil, card)

	replacement := sampleCard(card.PK)
	replacement.Status = StatusBanned
	created, err = st.createCard(context.Background(), replacement)
	if err != nil || created {
		t.Fatalf("碰撞应返回 created=false: created=%v err=%v", created, err)
	}
	got, _ = st.getCard(context.Background(), card.PK)
	if got.Status != card.Status {
		t.Fatalf("碰撞事务不得改主值: got=%+v", got)
	}
	for _, entry := range cardIndexEntries(replacement) {
		if (entry.Family == cardIndexStatus || entry.Family == cardIndexStatusBatch) && cardIndexItemExists(t, st, entry) {
			t.Fatalf("碰撞事务不得写替代状态索引: %+v", entry)
		}
	}
}

func TestCasCardAtomicallyMaintainsIndexesAcrossTransitions(t *testing.T) {
	st := newTestStore(t)
	current := sampleCard("EZEY-1000-0000-0002")
	if created, err := st.createCard(context.Background(), current); err != nil || !created {
		t.Fatalf("创建: created=%v err=%v", created, err)
	}
	machine := strings.Repeat("A1B2C3D4", 8)
	device := strings.Repeat("F0E1D2C3", 8)
	transitions := []struct {
		name   string
		mutate func(*Card)
	}{
		{"activate", func(c *Card) { c.Status = StatusBound; c.MachineHash = machine; c.Gen++ }},
		{"migrate-device", func(c *Card) { c.DeviceID = device; c.DeviceVersion = 1; c.Gen++ }},
		{"ban", func(c *Card) { c.Status = StatusBanned; c.Gen++ }},
		{"unban", func(c *Card) { c.Status = StatusBound; c.Gen++ }},
		{"unbind", func(c *Card) {
			c.Status = StatusInactive
			c.MachineHash = ""
			c.DeviceID = ""
			c.DeviceVersion = 0
			c.Gen++
		}},
	}
	for _, transition := range transitions {
		t.Run(transition.name, func(t *testing.T) {
			previous := *current
			next := previous
			transition.mutate(&next)
			ok, err := st.casCard(context.Background(), &previous, transition.mutate)
			if err != nil || !ok {
				t.Fatalf("CAS: ok=%v err=%v", ok, err)
			}
			got, err := st.getCard(context.Background(), previous.PK)
			if err != nil || !reflect.DeepEqual(got, &next) {
				t.Fatalf("主值转换错误: got=%+v want=%+v err=%v", got, &next, err)
			}
			assertCardIndexes(t, st, &previous, &next)
			current = got
		})
	}
}

func TestCasCardStaleTransactionLeavesCardAndIndexesUnchanged(t *testing.T) {
	st := newTestStore(t)
	base := sampleCard("EZEY-1000-0000-0003")
	if created, err := st.createCard(context.Background(), base); err != nil || !created {
		t.Fatalf("创建: created=%v err=%v", created, err)
	}
	winner := *base
	ok, err := st.casCard(context.Background(), &winner, func(c *Card) { c.Status = StatusBound; c.Gen++ })
	if err != nil || !ok {
		t.Fatalf("胜者 CAS: ok=%v err=%v", ok, err)
	}
	loser := *base
	ok, err = st.casCard(context.Background(), &loser, func(c *Card) { c.Status = StatusBanned; c.Gen++ })
	if err != nil || ok {
		t.Fatalf("陈旧 CAS 应失败且无错误: ok=%v err=%v", ok, err)
	}
	got, _ := st.getCard(context.Background(), base.PK)
	want := *base
	want.Status = StatusBound
	want.Gen++
	if !reflect.DeepEqual(got, &want) {
		t.Fatalf("陈旧事务改变主值: got=%+v want=%+v", got, &want)
	}
	assertCardIndexes(t, st, base, &want)
	banned := *base
	banned.Status = StatusBanned
	for _, entry := range cardIndexEntries(&banned) {
		if (entry.Family == cardIndexStatus || entry.Family == cardIndexStatusBatch) && cardIndexItemExists(t, st, entry) {
			t.Fatalf("陈旧事务残留 banned 索引: %+v", entry)
		}
	}
}

func TestCasCardUsesLightweightWriteUnlessIndexMembershipChanges(t *testing.T) {
	s, recorder := newRecordedListServer(t)
	card := sampleCard("EZEY-1000-0000-0004")
	if created, err := s.store.createCard(context.Background(), card); err != nil || !created {
		t.Fatalf("创建: created=%v err=%v", created, err)
	}
	recorder.reset()
	ok, err := s.store.casCard(context.Background(), card, func(c *Card) { c.VerifyCount++ })
	if err != nil || !ok {
		t.Fatalf("轻量 CAS: ok=%v err=%v", ok, err)
	}
	if recorder.count("UpdateItem") == 0 || recorder.count("TransactWriteItems") != 0 {
		t.Fatalf("非索引字段应走 UpdateItem: %v", recorder.snapshot())
	}
	current, _ := s.store.getCard(context.Background(), card.PK)
	recorder.reset()
	ok, err = s.store.casCard(context.Background(), current, func(c *Card) { c.Status = StatusBound })
	if err != nil || !ok {
		t.Fatalf("索引 CAS: ok=%v err=%v", ok, err)
	}
	if recorder.count("TransactWriteItems") == 0 {
		t.Fatalf("索引字段应走事务: %v", recorder.snapshot())
	}
}
