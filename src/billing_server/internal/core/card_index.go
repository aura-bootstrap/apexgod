package core

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const (
	cardIndexVersion = "v1"
	cardIndexNS      = keyNS + "card-index:" + cardIndexVersion + ":"
	cardIndexReadyPK = cardIndexNS + "control"
	cardIndexReadySK = "ready"
)

type cardIndexFamily string

const (
	cardIndexAll         cardIndexFamily = "all"
	cardIndexStatus      cardIndexFamily = "status"
	cardIndexBatch       cardIndexFamily = "batch"
	cardIndexStatusBatch cardIndexFamily = "status-batch"
	cardIndexKey         cardIndexFamily = "key"
	cardIndexMachine     cardIndexFamily = "machine"
)

type cardIndexEntry struct {
	PK      string
	SK      string
	CardKey string
	Family  cardIndexFamily
}

func cardIndexPartition(family cardIndexFamily, values ...string) string {
	var b strings.Builder
	b.WriteString(cardIndexNS)
	b.WriteString(string(family))
	for _, value := range values {
		b.WriteByte(':')
		b.WriteString(base64.RawURLEncoding.EncodeToString([]byte(value)))
	}
	return b.String()
}

func cardTimeSortKey(createdAt int64, cardKey string) string {
	return fmt.Sprintf("%020d:%s", uint64(math.MaxInt64-createdAt), strings.ToUpper(cardKey))
}

func cardKeySortKey(cardKey string) string {
	return strings.ToUpper(cardKey)
}

func cardMachineSortKey(machine, cardKey string) string {
	return normalizeMachineFilter(machine) + ":" + strings.ToUpper(cardKey)
}

func cardIndexEntries(c *Card) []cardIndexEntry {
	entries := []cardIndexEntry{
		{PK: cardIndexPartition(cardIndexAll), SK: cardTimeSortKey(c.CreatedAt, c.PK), CardKey: c.PK, Family: cardIndexAll},
		{PK: cardIndexPartition(cardIndexStatus, c.Status), SK: cardTimeSortKey(c.CreatedAt, c.PK), CardKey: c.PK, Family: cardIndexStatus},
		{PK: cardIndexPartition(cardIndexBatch, c.Batch), SK: cardTimeSortKey(c.CreatedAt, c.PK), CardKey: c.PK, Family: cardIndexBatch},
		{PK: cardIndexPartition(cardIndexStatusBatch, c.Status, c.Batch), SK: cardTimeSortKey(c.CreatedAt, c.PK), CardKey: c.PK, Family: cardIndexStatusBatch},
		{PK: cardIndexPartition(cardIndexKey), SK: cardKeySortKey(c.PK), CardKey: c.PK, Family: cardIndexKey},
	}
	machines := map[string]struct{}{}
	for _, value := range []string{c.DeviceID, c.MachineHash} {
		normalized := normalizeMachineFilter(value)
		if normalized == "" {
			continue
		}
		machines[normalized] = struct{}{}
	}
	for machine := range machines {
		entries = append(entries, cardIndexEntry{
			PK: cardIndexPartition(cardIndexMachine), SK: cardMachineSortKey(machine, c.PK),
			CardKey: c.PK, Family: cardIndexMachine,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].PK != entries[j].PK {
			return entries[i].PK < entries[j].PK
		}
		return entries[i].SK < entries[j].SK
	})
	return entries
}

func cardIndexItem(entry cardIndexEntry) map[string]ddbtypes.AttributeValue {
	return map[string]ddbtypes.AttributeValue{
		"pk":       &ddbtypes.AttributeValueMemberB{Value: []byte(entry.PK)},
		"sk":       &ddbtypes.AttributeValueMemberB{Value: []byte(entry.SK)},
		"card_key": &ddbtypes.AttributeValueMemberS{Value: entry.CardKey},
		"family":   &ddbtypes.AttributeValueMemberS{Value: string(entry.Family)},
	}
}

func cardValueKey(cardKey string) map[string]ddbtypes.AttributeValue {
	return map[string]ddbtypes.AttributeValue{
		"pk": &ddbtypes.AttributeValueMemberB{Value: []byte(keyCard + cardKey)},
		"sk": &ddbtypes.AttributeValueMemberB{Value: []byte{0x00}},
	}
}

func cardMetaKey(cardKey string) map[string]ddbtypes.AttributeValue {
	return map[string]ddbtypes.AttributeValue{
		"pk": &ddbtypes.AttributeValueMemberB{Value: []byte(keyCard + cardKey)},
		"sk": &ddbtypes.AttributeValueMemberB{Value: []byte{0x02}},
	}
}

func cardIndexDynamoKey(entry cardIndexEntry) map[string]ddbtypes.AttributeValue {
	return map[string]ddbtypes.AttributeValue{
		"pk": &ddbtypes.AttributeValueMemberB{Value: []byte(entry.PK)},
		"sk": &ddbtypes.AttributeValueMemberB{Value: []byte(entry.SK)},
	}
}

func cardIndexEntryID(entry cardIndexEntry) string {
	return entry.PK + "\x00" + entry.SK
}

func cardIndexDiff(old, next *Card) (remove, add []cardIndexEntry) {
	oldByID := map[string]cardIndexEntry{}
	for _, entry := range cardIndexEntries(old) {
		oldByID[cardIndexEntryID(entry)] = entry
	}
	nextByID := map[string]cardIndexEntry{}
	for _, entry := range cardIndexEntries(next) {
		nextByID[cardIndexEntryID(entry)] = entry
	}
	for id, entry := range oldByID {
		if _, ok := nextByID[id]; !ok {
			remove = append(remove, entry)
		}
	}
	for id, entry := range nextByID {
		if _, ok := oldByID[id]; !ok {
			add = append(add, entry)
		}
	}
	sort.Slice(remove, func(i, j int) bool { return cardIndexEntryID(remove[i]) < cardIndexEntryID(remove[j]) })
	sort.Slice(add, func(i, j int) bool { return cardIndexEntryID(add[i]) < cardIndexEntryID(add[j]) })
	return remove, add
}

func transactionConditionFailed(err error) bool {
	var conditional *ddbtypes.ConditionalCheckFailedException
	if errors.As(err, &conditional) {
		return true
	}
	var canceled *ddbtypes.TransactionCanceledException
	if !errors.As(err, &canceled) {
		return false
	}
	for _, reason := range canceled.CancellationReasons {
		if reason.Code != nil && *reason.Code == "ConditionalCheckFailed" {
			return true
		}
	}
	return false
}

func (st *store) createCardWithIndexes(ctx context.Context, c *Card) (bool, error) {
	items := []ddbtypes.TransactWriteItem{
		{Put: &ddbtypes.Put{
			TableName: aws.String(st.tableName),
			Item: map[string]ddbtypes.AttributeValue{
				"pk":  &ddbtypes.AttributeValueMemberB{Value: []byte(keyCard + c.PK)},
				"sk":  &ddbtypes.AttributeValueMemberB{Value: []byte{0x02}},
				"t":   &ddbtypes.AttributeValueMemberS{Value: "str"},
				"cnt": &ddbtypes.AttributeValueMemberN{Value: "0"},
			},
			ConditionExpression:      aws.String("attribute_not_exists(#t) OR #exp <= :now"),
			ExpressionAttributeNames: map[string]string{"#t": "t", "#exp": "exp"},
			ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{
				":now": &ddbtypes.AttributeValueMemberN{Value: fmt.Sprintf("%d", st.now().Unix())},
			},
		}},
		{Put: &ddbtypes.Put{
			TableName: aws.String(st.tableName),
			Item: map[string]ddbtypes.AttributeValue{
				"pk":  &ddbtypes.AttributeValueMemberB{Value: []byte(keyCard + c.PK)},
				"sk":  &ddbtypes.AttributeValueMemberB{Value: []byte{0x00}},
				"val": &ddbtypes.AttributeValueMemberS{Value: mustMarshal(cardToStored(c))},
			},
		}},
	}
	for _, entry := range cardIndexEntries(c) {
		items = append(items, ddbtypes.TransactWriteItem{Put: &ddbtypes.Put{
			TableName: aws.String(st.tableName), Item: cardIndexItem(entry),
		}})
	}
	_, err := st.ddb.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	if transactionConditionFailed(err) {
		return false, nil
	}
	return err == nil, err
}

func (st *store) casCardWithIndexes(ctx context.Context, old, next *Card, remove, add []cardIndexEntry) (bool, error) {
	items := []ddbtypes.TransactWriteItem{{Update: &ddbtypes.Update{
		TableName:           aws.String(st.tableName),
		Key:                 cardValueKey(old.PK),
		UpdateExpression:    aws.String("SET #val = :new"),
		ConditionExpression: aws.String("#val = :old"),
		ExpressionAttributeNames: map[string]string{
			"#val": "val",
		},
		ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{
			":old": &ddbtypes.AttributeValueMemberS{Value: mustMarshal(cardToStored(old))},
			":new": &ddbtypes.AttributeValueMemberS{Value: mustMarshal(cardToStored(next))},
		},
	}}}
	for _, entry := range remove {
		items = append(items, ddbtypes.TransactWriteItem{Delete: &ddbtypes.Delete{
			TableName: aws.String(st.tableName), Key: cardIndexDynamoKey(entry),
		}})
	}
	for _, entry := range add {
		items = append(items, ddbtypes.TransactWriteItem{Put: &ddbtypes.Put{
			TableName: aws.String(st.tableName), Item: cardIndexItem(entry),
		}})
	}
	_, err := st.ddb.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	if transactionConditionFailed(err) {
		return false, nil
	}
	return err == nil, err
}

type cardIndexQuery struct {
	Family    cardIndexFamily
	Partition string
	Prefix    string
	Lower     []byte
	Upper     []byte
}

func planCardIndexQuery(f CardFilter) (cardIndexQuery, bool) {
	if f.From > 0 && f.To > 0 && f.From > f.To {
		return cardIndexQuery{}, false
	}
	if f.KeyPrefix != "" {
		return cardIndexQuery{
			Family: cardIndexKey, Partition: cardIndexPartition(cardIndexKey),
			Prefix: strings.ToUpper(f.KeyPrefix),
		}, true
	}
	if machine := normalizeMachineFilter(f.Machine); machine != "" {
		return cardIndexQuery{
			Family: cardIndexMachine, Partition: cardIndexPartition(cardIndexMachine),
			Prefix: machine,
		}, true
	}
	query := cardIndexQuery{}
	switch {
	case f.Status != "" && f.Batch != "":
		query.Family = cardIndexStatusBatch
		query.Partition = cardIndexPartition(cardIndexStatusBatch, f.Status, f.Batch)
	case f.Batch != "":
		query.Family = cardIndexBatch
		query.Partition = cardIndexPartition(cardIndexBatch, f.Batch)
	case f.Status != "":
		query.Family = cardIndexStatus
		query.Partition = cardIndexPartition(cardIndexStatus, f.Status)
	default:
		query.Family = cardIndexAll
		query.Partition = cardIndexPartition(cardIndexAll)
	}
	if f.To > 0 {
		query.Lower = []byte(fmt.Sprintf("%020d:", uint64(math.MaxInt64-f.To)))
	}
	if f.From > 0 {
		query.Upper = append([]byte(fmt.Sprintf("%020d:", uint64(math.MaxInt64-f.From))), 0xff)
	}
	return query, true
}

func (st *store) queryCardIndex(ctx context.Context, query cardIndexQuery) ([]string, error) {
	names := map[string]string{"#pk": "pk", "#card": "card_key"}
	values := map[string]ddbtypes.AttributeValue{
		":pk": &ddbtypes.AttributeValueMemberB{Value: []byte(query.Partition)},
	}
	condition := "#pk = :pk"
	switch {
	case query.Prefix != "":
		names["#sk"] = "sk"
		condition += " AND begins_with(#sk, :prefix)"
		values[":prefix"] = &ddbtypes.AttributeValueMemberB{Value: []byte(query.Prefix)}
	case query.Lower != nil && query.Upper != nil:
		names["#sk"] = "sk"
		condition += " AND #sk BETWEEN :lower AND :upper"
		values[":lower"] = &ddbtypes.AttributeValueMemberB{Value: query.Lower}
		values[":upper"] = &ddbtypes.AttributeValueMemberB{Value: query.Upper}
	case query.Lower != nil:
		names["#sk"] = "sk"
		condition += " AND #sk >= :lower"
		values[":lower"] = &ddbtypes.AttributeValueMemberB{Value: query.Lower}
	case query.Upper != nil:
		names["#sk"] = "sk"
		condition += " AND #sk <= :upper"
		values[":upper"] = &ddbtypes.AttributeValueMemberB{Value: query.Upper}
	}

	seen := map[string]struct{}{}
	keys := make([]string, 0)
	var start map[string]ddbtypes.AttributeValue
	for {
		out, err := st.ddb.Query(ctx, &dynamodb.QueryInput{
			TableName:                 aws.String(st.tableName),
			ConsistentRead:            aws.Bool(true),
			KeyConditionExpression:    aws.String(condition),
			ExpressionAttributeNames:  names,
			ExpressionAttributeValues: values,
			ExclusiveStartKey:         start,
			ProjectionExpression:      aws.String("#card"),
		})
		if err != nil {
			return nil, err
		}
		for _, item := range out.Items {
			cardKey, ok := item["card_key"].(*ddbtypes.AttributeValueMemberS)
			if !ok || cardKey.Value == "" {
				continue
			}
			if _, ok := seen[cardKey.Value]; ok {
				continue
			}
			seen[cardKey.Value] = struct{}{}
			keys = append(keys, cardKey.Value)
		}
		if len(out.LastEvaluatedKey) == 0 {
			return keys, nil
		}
		start = out.LastEvaluatedKey
	}
}

func (st *store) cardsByIndexKeys(ctx context.Context, keys []string) ([]Card, error) {
	logicalKeys := make([]string, len(keys))
	for i, key := range keys {
		logicalKeys[i] = keyCard + key
	}
	values, err := st.cli.WithContext(ctx).BatchGET(logicalKeys...)
	if err != nil {
		return nil, err
	}
	cards := make([]Card, 0, len(keys))
	for _, key := range logicalKeys {
		value, ok := values[key]
		if !ok {
			continue
		}
		var stored cardStored
		if err := json.Unmarshal([]byte(value.String()), &stored); err != nil {
			return nil, err
		}
		cards = append(cards, *storedToCard(&stored))
	}
	return cards, nil
}

type cardListCursorV1 struct {
	Version   string `json:"v"`
	Plan      string `json:"p"`
	Filter    string `json:"f"`
	CreatedAt int64  `json:"c"`
	CardKey   string `json:"k"`
}

func cardListFilterDigest(f CardFilter) string {
	canonical := struct {
		Status    string `json:"status"`
		Batch     string `json:"batch"`
		KeyPrefix string `json:"key_prefix"`
		Machine   string `json:"machine"`
		From      int64  `json:"from"`
		To        int64  `json:"to"`
	}{
		Status: f.Status, Batch: f.Batch, KeyPrefix: f.KeyPrefix,
		Machine: normalizeMachineFilter(f.Machine), From: f.From, To: f.To,
	}
	body, _ := json.Marshal(canonical)
	digest := sha256.Sum256(body)
	return base64.RawURLEncoding.EncodeToString(digest[:16])
}

func encodeCardListCursor(query cardIndexQuery, f CardFilter, card Card) string {
	body, _ := json.Marshal(cardListCursorV1{
		Version: cardIndexVersion, Plan: string(query.Family), Filter: cardListFilterDigest(f),
		CreatedAt: card.CreatedAt, CardKey: card.PK,
	})
	return base64.RawURLEncoding.EncodeToString(body)
}

func decodeCardListCursor(raw string, query cardIndexQuery, f CardFilter) (*cardListCursorV1, error) {
	if raw == "" {
		return nil, nil
	}
	body, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	var cursor cardListCursorV1
	if err := json.Unmarshal(body, &cursor); err != nil {
		return nil, err
	}
	if cursor.Version != cardIndexVersion || cursor.Plan != string(query.Family) ||
		cursor.Filter != cardListFilterDigest(f) || cursor.CardKey == "" {
		return nil, errors.New("cursor does not match query")
	}
	return &cursor, nil
}

func (st *store) cardIndexReady(ctx context.Context) (bool, error) {
	out, err := st.ddb.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(st.tableName),
		ConsistentRead: aws.Bool(true),
		Key: map[string]ddbtypes.AttributeValue{
			"pk": &ddbtypes.AttributeValueMemberB{Value: []byte(cardIndexReadyPK)},
			"sk": &ddbtypes.AttributeValueMemberB{Value: []byte(cardIndexReadySK)},
		},
	})
	if err != nil {
		return false, err
	}
	version, ok := out.Item["version"].(*ddbtypes.AttributeValueMemberS)
	return ok && version.Value == cardIndexVersion, nil
}

func (st *store) setCardIndexReady(ctx context.Context) error {
	_, err := st.ddb.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(st.tableName),
		Item: map[string]ddbtypes.AttributeValue{
			"pk":        &ddbtypes.AttributeValueMemberB{Value: []byte(cardIndexReadyPK)},
			"sk":        &ddbtypes.AttributeValueMemberB{Value: []byte(cardIndexReadySK)},
			"version":   &ddbtypes.AttributeValueMemberS{Value: cardIndexVersion},
			"ready_at":  &ddbtypes.AttributeValueMemberN{Value: fmt.Sprintf("%d", st.now().Unix())},
			"item_type": &ddbtypes.AttributeValueMemberS{Value: "card-index-control"},
		},
	})
	return err
}

func (st *store) clearCardIndexReady(ctx context.Context) error {
	_, err := st.ddb.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: aws.String(st.tableName),
		Key: map[string]ddbtypes.AttributeValue{
			"pk": &ddbtypes.AttributeValueMemberB{Value: []byte(cardIndexReadyPK)},
			"sk": &ddbtypes.AttributeValueMemberB{Value: []byte(cardIndexReadySK)},
		},
	})
	return err
}

type CardIndexRecord struct {
	PK      string
	SK      string
	CardKey string
	Family  string
}

func CardIndexRecords(card *Card) []CardIndexRecord {
	entries := cardIndexEntries(card)
	records := make([]CardIndexRecord, len(entries))
	for i, entry := range entries {
		records[i] = CardIndexRecord{
			PK: entry.PK, SK: entry.SK, CardKey: entry.CardKey, Family: string(entry.Family)}
	}
	return records
}

func DecodeStoredCardIndexSource(item map[string]ddbtypes.AttributeValue) (*Card, string, bool, error) {
	pk, ok := item["pk"].(*ddbtypes.AttributeValueMemberB)
	if !ok || !strings.HasPrefix(string(pk.Value), keyCard) {
		return nil, "", false, nil
	}
	sk, ok := item["sk"].(*ddbtypes.AttributeValueMemberB)
	if !ok || len(sk.Value) != 1 || sk.Value[0] != 0x00 {
		return nil, "", false, nil
	}
	value, ok := item["val"].(*ddbtypes.AttributeValueMemberS)
	if !ok {
		return nil, "", false, errors.New("card value item missing val")
	}
	var stored cardStored
	if err := json.Unmarshal([]byte(value.Value), &stored); err != nil {
		return nil, "", false, err
	}
	return storedToCard(&stored), value.Value, true, nil
}

func LoadStoredCardIndexSource(ctx context.Context, db *dynamodb.Client, table, cardKey string) (*Card, string, bool, error) {
	out, err := db.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(table), ConsistentRead: aws.Bool(true), Key: cardValueKey(cardKey),
	})
	if err != nil {
		return nil, "", false, err
	}
	if len(out.Item) == 0 {
		return nil, "", false, nil
	}
	return DecodeStoredCardIndexSource(out.Item)
}

func DecodeCardIndexRecord(item map[string]ddbtypes.AttributeValue) (CardIndexRecord, bool, error) {
	pk, ok := item["pk"].(*ddbtypes.AttributeValueMemberB)
	if !ok || !strings.HasPrefix(string(pk.Value), cardIndexNS) || string(pk.Value) == cardIndexReadyPK {
		return CardIndexRecord{}, false, nil
	}
	if len(item) != 4 {
		return CardIndexRecord{}, false, errors.New("card index item attributes invalid")
	}
	sk, skOK := item["sk"].(*ddbtypes.AttributeValueMemberB)
	cardKey, keyOK := item["card_key"].(*ddbtypes.AttributeValueMemberS)
	family, familyOK := item["family"].(*ddbtypes.AttributeValueMemberS)
	if !skOK || !keyOK || !familyOK || cardKey.Value == "" || family.Value == "" {
		return CardIndexRecord{}, false, errors.New("card index item fields invalid")
	}
	return CardIndexRecord{
		PK: string(pk.Value), SK: string(sk.Value), CardKey: cardKey.Value, Family: family.Value,
	}, true, nil
}

func cardIndexRecordID(record CardIndexRecord) string {
	return record.PK + "\x00" + record.SK
}

func cardIndexRecordEntry(record CardIndexRecord) cardIndexEntry {
	return cardIndexEntry{
		PK: record.PK, SK: record.SK, CardKey: record.CardKey, Family: cardIndexFamily(record.Family),
	}
}

func ApplyCardIndexSnapshot(ctx context.Context, db *dynamodb.Client, table, raw string, card *Card, existing []CardIndexRecord) (bool, error) {
	existingByID := make(map[string]CardIndexRecord, len(existing))
	for _, record := range existing {
		existingByID[cardIndexRecordID(record)] = record
	}
	expected := CardIndexRecords(card)
	expectedByID := make(map[string]CardIndexRecord, len(expected))
	for _, record := range expected {
		expectedByID[cardIndexRecordID(record)] = record
	}
	items := []ddbtypes.TransactWriteItem{{ConditionCheck: &ddbtypes.ConditionCheck{
		TableName: aws.String(table), Key: cardValueKey(card.PK),
		ConditionExpression:      aws.String("#val = :raw"),
		ExpressionAttributeNames: map[string]string{"#val": "val"},
		ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{
			":raw": &ddbtypes.AttributeValueMemberS{Value: raw},
		},
	}}}
	for id, record := range existingByID {
		if _, ok := expectedByID[id]; ok {
			continue
		}
		items = append(items, ddbtypes.TransactWriteItem{Delete: &ddbtypes.Delete{
			TableName: aws.String(table), Key: cardIndexDynamoKey(cardIndexRecordEntry(record)),
		}})
	}
	for id, record := range expectedByID {
		if existingRecord, ok := existingByID[id]; ok && existingRecord == record {
			continue
		}
		items = append(items, ddbtypes.TransactWriteItem{Put: &ddbtypes.Put{
			TableName: aws.String(table), Item: cardIndexItem(cardIndexRecordEntry(record)),
		}})
	}
	if len(items) == 1 {
		return true, nil
	}
	if len(items) > 100 {
		return false, errors.New("card index repair exceeds transaction limit")
	}
	_, err := db.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	if transactionConditionFailed(err) {
		return false, nil
	}
	return err == nil, err
}

func VerifyCardIndexRecords(card *Card, actual []CardIndexRecord) error {
	expected := CardIndexRecords(card)
	if len(actual) != len(expected) {
		return fmt.Errorf("card %s index count=%d want=%d", card.PK, len(actual), len(expected))
	}
	actualByID := make(map[string]CardIndexRecord, len(actual))
	for _, record := range actual {
		if record.CardKey != card.PK {
			return fmt.Errorf("card %s index points to %s", card.PK, record.CardKey)
		}
		actualByID[cardIndexRecordID(record)] = record
	}
	for _, record := range expected {
		if actualByID[cardIndexRecordID(record)] != record {
			return fmt.Errorf("card %s index missing or mismatched: %s/%s", card.PK, record.PK, record.SK)
		}
	}
	return nil
}
