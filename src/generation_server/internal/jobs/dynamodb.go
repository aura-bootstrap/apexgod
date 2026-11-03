package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const scheduleIndexName = "schedule-index"

type DynamoDBAPI interface {
	GetItem(context.Context, *dynamodb.GetItemInput, ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error)
	TransactWriteItems(context.Context, *dynamodb.TransactWriteItemsInput, ...func(*dynamodb.Options)) (*dynamodb.TransactWriteItemsOutput, error)
	Query(context.Context, *dynamodb.QueryInput, ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error)
}

type DynamoDBRepository struct {
	client DynamoDBAPI
	table  string
}

func NewDynamoDBRepository(client DynamoDBAPI, table string) (*DynamoDBRepository, error) {
	if client == nil || table == "" {
		return nil, errors.New("DynamoDB client and table are required")
	}
	return &DynamoDBRepository{client: client, table: table}, nil
}

func NewDynamoDBClient(cfg aws.Config) (*dynamodb.Client, error) {
	runtime := strings.ToLower(strings.TrimSpace(os.Getenv("FENGSHEN_SLICER_RUNTIME")))
	if runtime != "" && runtime != "test" && runtime != "prod" {
		return nil, fmt.Errorf("FENGSHEN_SLICER_RUNTIME 仅支持 test/prod: %s", runtime)
	}
	if runtime != "test" {
		return dynamodb.NewFromConfig(cfg), nil
	}
	endpoint := strings.TrimSpace(os.Getenv("DDB_ENDPOINT"))
	if endpoint == "" {
		endpoint = "http://127.0.0.1:8000"
	}
	if !loopbackHTTPURL(endpoint) {
		return nil, fmt.Errorf("test 环境的 DDB_ENDPOINT 必须是回环 HTTP 地址")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	return dynamodb.NewFromConfig(cfg, func(options *dynamodb.Options) {
		options.BaseEndpoint = aws.String(endpoint)
		options.Credentials = aws.NewCredentialsCache(aws.CredentialsProviderFunc(
			func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{AccessKeyID: "x", SecretAccessKey: "x"}, nil
			}))
	}), nil
}

func loopbackHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" {
		return false
	}
	host := parsed.Hostname()
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

type storedJob struct {
	PK         string `dynamodbav:"pk"`
	SK         string `dynamodbav:"sk"`
	Entity     string `dynamodbav:"entity"`
	Payload    []byte `dynamodbav:"payload"`
	Version    int64  `dynamodbav:"version"`
	SchedulePK string `dynamodbav:"schedule_pk,omitempty"`
	ScheduleSK string `dynamodbav:"schedule_sk,omitempty"`
	TTL        int64  `dynamodbav:"settled_ttl,omitempty"`
}

type storedIdempotency struct {
	PK      string `dynamodbav:"pk"`
	SK      string `dynamodbav:"sk"`
	Entity  string `dynamodbav:"entity"`
	Payload []byte `dynamodbav:"payload"`
}

type storedReservation struct {
	PK      string `dynamodbav:"pk"`
	SK      string `dynamodbav:"sk"`
	Entity  string `dynamodbav:"entity"`
	Payload []byte `dynamodbav:"payload"`
	State   string `dynamodbav:"state"`
	Version int64  `dynamodbav:"version"`
	TTL     int64  `dynamodbav:"settled_ttl,omitempty"`
}

type storedImage struct {
	PK      string `dynamodbav:"pk"`
	SK      string `dynamodbav:"sk"`
	Entity  string `dynamodbav:"entity"`
	Payload []byte `dynamodbav:"payload"`
	State   string `dynamodbav:"state"`
	Version int64  `dynamodbav:"version"`
	TTL     int64  `dynamodbav:"settled_ttl"`
}

func hashKeyPart(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func jobKey(jobID string) map[string]ddbtypes.AttributeValue {
	return map[string]ddbtypes.AttributeValue{
		"pk": &ddbtypes.AttributeValueMemberS{Value: "JOB#" + jobID},
		"sk": &ddbtypes.AttributeValueMemberS{Value: "META"},
	}
}

func imageKey(imageID string) map[string]ddbtypes.AttributeValue {
	return map[string]ddbtypes.AttributeValue{
		"pk": &ddbtypes.AttributeValueMemberS{Value: "IMAGE#" + imageID},
		"sk": &ddbtypes.AttributeValueMemberS{Value: "VALIDATION"},
	}
}

func idempotencyKey(principal, key string) map[string]ddbtypes.AttributeValue {
	return map[string]ddbtypes.AttributeValue{
		"pk": &ddbtypes.AttributeValueMemberS{Value: "IDEM#" + hashKeyPart(principal)},
		"sk": &ddbtypes.AttributeValueMemberS{Value: "KEY#" + hashKeyPart(key)},
	}
}

func quotaPartition(principal string) string { return "QUOTA#" + hashKeyPart(principal) }

func reservationKey(principal, jobID string) map[string]ddbtypes.AttributeValue {
	return map[string]ddbtypes.AttributeValue{
		"pk": &ddbtypes.AttributeValueMemberS{Value: quotaPartition(principal)},
		"sk": &ddbtypes.AttributeValueMemberS{Value: "RESERVATION#" + jobID},
	}
}

func accountKey(principal string) map[string]ddbtypes.AttributeValue {
	return map[string]ddbtypes.AttributeValue{
		"pk": &ddbtypes.AttributeValueMemberS{Value: quotaPartition(principal)},
		"sk": &ddbtypes.AttributeValueMemberS{Value: "ACCOUNT"},
	}
}

// settledTerminalTTL returns an expiry only after both the job and its quota
// reservation have reached a consistent terminal settlement. In particular,
// active and needs_review records must never disappear while quota or upstream
// submission evidence is still unresolved.
func settledTerminalTTL(job *contracts.Job) int64 {
	if job == nil || job.RetainUntil.IsZero() {
		return 0
	}
	settled := (job.Status == contracts.JobSucceeded && job.QuotaReservation.State == contracts.QuotaConsumed) ||
		((job.Status == contracts.JobFailed || job.Status == contracts.JobCancelled) && job.QuotaReservation.State == contracts.QuotaReleased)
	if !settled {
		return 0
	}
	return job.RetainUntil.Add(30 * 24 * time.Hour).Unix()
}

func makeJobItem(job *contracts.Job) (map[string]ddbtypes.AttributeValue, error) {
	payload, err := json.Marshal(job)
	if err != nil {
		return nil, err
	}
	item := storedJob{
		PK: "JOB#" + job.ID, SK: "META", Entity: "job", Payload: payload,
		Version: job.Version, TTL: settledTerminalTTL(job),
	}
	if job.Status.Active() && !job.NextPollAt.IsZero() {
		item.SchedulePK = "ACTIVE"
		item.ScheduleSK = fmt.Sprintf("%020d", job.NextPollAt.UnixMilli())
	}
	return attributevalue.MarshalMap(item)
}

// Idempotency records are persistent tombstones. Even after a settled job and
// its artifacts expire, the tombstone prevents an old request from being
// accepted as new work; it never authorizes submission by itself.
func makeIdempotencyItem(record *contracts.IdempotencyRecord) (map[string]ddbtypes.AttributeValue, error) {
	payload, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	key := idempotencyKey(record.Principal, record.IdempotencyKey)
	item := storedIdempotency{
		PK:     key["pk"].(*ddbtypes.AttributeValueMemberS).Value,
		SK:     key["sk"].(*ddbtypes.AttributeValueMemberS).Value,
		Entity: "idempotency", Payload: payload,
	}
	return attributevalue.MarshalMap(item)
}

func makeReservationItem(job *contracts.Job) (map[string]ddbtypes.AttributeValue, error) {
	payload, err := json.Marshal(job.QuotaReservation)
	if err != nil {
		return nil, err
	}
	key := reservationKey(job.Principal, job.ID)
	item := storedReservation{
		PK:     key["pk"].(*ddbtypes.AttributeValueMemberS).Value,
		SK:     key["sk"].(*ddbtypes.AttributeValueMemberS).Value,
		Entity: "quota_reservation", Payload: payload, State: string(job.QuotaReservation.State),
		Version: job.Version, TTL: settledTerminalTTL(job),
	}
	return attributevalue.MarshalMap(item)
}

func makeImageItem(record *contracts.ImageValidation) (map[string]ddbtypes.AttributeValue, error) {
	payload, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	key := imageKey(record.ImageID)
	item := storedImage{
		PK: key["pk"].(*ddbtypes.AttributeValueMemberS).Value, SK: key["sk"].(*ddbtypes.AttributeValueMemberS).Value,
		Entity: "image_validation", Payload: payload, State: string(record.Status),
		Version: record.Version, TTL: record.ExpiresAt.Unix(),
	}
	return attributevalue.MarshalMap(item)
}

func (r *DynamoDBRepository) existingIdempotency(ctx context.Context, candidate *contracts.Job, record *contracts.IdempotencyRecord) (*contracts.Job, error) {
	output, err := r.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(r.table), Key: idempotencyKey(record.Principal, record.IdempotencyKey),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return nil, err
	}
	if len(output.Item) == 0 {
		return nil, nil
	}
	var stored storedIdempotency
	if err := attributevalue.UnmarshalMap(output.Item, &stored); err != nil {
		return nil, err
	}
	var existing contracts.IdempotencyRecord
	if err := json.Unmarshal(stored.Payload, &existing); err != nil {
		return nil, err
	}
	if existing.RequestHash != record.RequestHash || existing.JobID != record.JobID {
		return nil, ErrIdempotencyConflict
	}
	job, err := r.Get(ctx, existing.JobID)
	if err != nil {
		return nil, err
	}
	if job.AccessTokenHash != candidate.AccessTokenHash || job.RequestHash != candidate.RequestHash ||
		job.IdempotencyKey != candidate.IdempotencyKey || job.Principal != candidate.Principal {
		return nil, ErrIdempotencyConflict
	}
	return job, nil
}

func (r *DynamoDBRepository) Create(ctx context.Context, job *contracts.Job, record *contracts.IdempotencyRecord, image *contracts.ImageValidation) (*contracts.Job, bool, error) {
	if err := validateCreate(job, record, image); err != nil {
		return nil, false, err
	}
	existing, err := r.existingIdempotency(ctx, job, record)
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		return CloneJob(existing), false, nil
	}
	jobItem, err := makeJobItem(job)
	if err != nil {
		return nil, false, err
	}
	idemItem, err := makeIdempotencyItem(record)
	if err != nil {
		return nil, false, err
	}
	reservationItem, err := makeReservationItem(job)
	if err != nil {
		return nil, false, err
	}
	consumed, err := consumeImage(image, job)
	if err != nil {
		return nil, false, err
	}
	imageItem, err := makeImageItem(consumed)
	if err != nil {
		return nil, false, err
	}
	_, err = r.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []ddbtypes.TransactWriteItem{
		{Put: &ddbtypes.Put{TableName: aws.String(r.table), Item: jobItem, ConditionExpression: aws.String("attribute_not_exists(pk)")}},
		{Put: &ddbtypes.Put{TableName: aws.String(r.table), Item: idemItem, ConditionExpression: aws.String("attribute_not_exists(pk)")}},
		{Put: &ddbtypes.Put{TableName: aws.String(r.table), Item: reservationItem, ConditionExpression: aws.String("attribute_not_exists(pk)")}},
		{Update: &ddbtypes.Update{
			TableName: aws.String(r.table), Key: accountKey(job.Principal),
			UpdateExpression: aws.String("SET reserved_units = if_not_exists(reserved_units, :zero) + :units, " +
				"active_jobs = if_not_exists(active_jobs, :zero) + :one, updated_at = :now"),
			ConditionExpression: aws.String("attribute_not_exists(pk) OR ((attribute_not_exists(reserved_units) OR reserved_units <= :remaining) AND " +
				"(attribute_not_exists(active_jobs) OR active_jobs < :job_limit))"),
			ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{
				":zero":      &ddbtypes.AttributeValueMemberN{Value: "0"},
				":one":       &ddbtypes.AttributeValueMemberN{Value: "1"},
				":units":     numberValue(job.QuotaReservation.Units),
				":remaining": numberValue(job.QuotaReservation.Limit - job.QuotaReservation.Units),
				":job_limit": numberValue(int64(job.PolicySnapshot.MaxJobsPerPrincipal)),
				":now":       numberValue(job.UpdatedAt.Unix()),
			},
		}},
		{Put: &ddbtypes.Put{
			TableName: aws.String(r.table), Item: imageItem,
			ConditionExpression:      aws.String("version = :image_expected AND #state = :validated"),
			ExpressionAttributeNames: map[string]string{"#state": "state"},
			ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{
				":image_expected": numberValue(image.Version),
				":validated":      &ddbtypes.AttributeValueMemberS{Value: string(contracts.ImageValidated)},
			},
		}},
	}})
	if err == nil {
		return CloneJob(job), true, nil
	}
	if existing, lookupErr := r.existingIdempotency(ctx, job, record); lookupErr == nil && existing != nil {
		return CloneJob(existing), false, nil
	} else if errors.Is(lookupErr, ErrIdempotencyConflict) {
		return nil, false, lookupErr
	}
	var cancelled *ddbtypes.TransactionCanceledException
	if errors.As(err, &cancelled) {
		for index, reason := range cancelled.CancellationReasons {
			if aws.ToString(reason.Code) == "ConditionalCheckFailed" && index == 3 {
				return nil, false, ErrQuotaExceeded
			}
			if aws.ToString(reason.Code) == "ConditionalCheckFailed" && index == 1 {
				return nil, false, ErrIdempotencyConflict
			}
			if aws.ToString(reason.Code) == "ConditionalCheckFailed" && index == 4 {
				return nil, false, ErrImageConflict
			}
		}
	}
	return nil, false, err
}

func numberValue(value int64) ddbtypes.AttributeValue {
	return &ddbtypes.AttributeValueMemberN{Value: fmt.Sprintf("%d", value)}
}

func (r *DynamoDBRepository) CreateImage(ctx context.Context, record *contracts.ImageValidation) error {
	if record == nil || record.Status != contracts.ImageUploaded || record.Version != 1 || record.Validate() != nil {
		return ErrImageConflict
	}
	item, err := makeImageItem(record)
	if err != nil {
		return err
	}
	_, err = r.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []ddbtypes.TransactWriteItem{
		{Put: &ddbtypes.Put{TableName: aws.String(r.table), Item: item, ConditionExpression: aws.String("attribute_not_exists(pk)")}},
	}})
	var cancelled *ddbtypes.TransactionCanceledException
	if errors.As(err, &cancelled) {
		return ErrImageConflict
	}
	return err
}

func (r *DynamoDBRepository) GetImage(ctx context.Context, imageID string) (*contracts.ImageValidation, error) {
	output, err := r.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(r.table), Key: imageKey(imageID), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return nil, err
	}
	if len(output.Item) == 0 {
		return nil, ErrImageNotFound
	}
	var stored storedImage
	if err := attributevalue.UnmarshalMap(output.Item, &stored); err != nil {
		return nil, err
	}
	var record contracts.ImageValidation
	if err := json.Unmarshal(stored.Payload, &record); err != nil {
		return nil, err
	}
	if record.Version != stored.Version || record.Status != contracts.ImageValidationStatus(stored.State) {
		return nil, errors.New("image payload metadata mismatch")
	}
	return &record, nil
}

func (r *DynamoDBRepository) SaveImage(ctx context.Context, expectedVersion int64, next *contracts.ImageValidation) error {
	if next == nil {
		return ErrImageConflict
	}
	old, err := r.GetImage(ctx, next.ImageID)
	if err != nil {
		return err
	}
	if old.Version != expectedVersion || contracts.ValidateImageTransition(old, next) != nil {
		return ErrImageConflict
	}
	item, err := makeImageItem(next)
	if err != nil {
		return err
	}
	_, err = r.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []ddbtypes.TransactWriteItem{
		{Put: &ddbtypes.Put{
			TableName: aws.String(r.table), Item: item, ConditionExpression: aws.String("version = :expected"),
			ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{":expected": numberValue(expectedVersion)},
		}},
	}})
	var cancelled *ddbtypes.TransactionCanceledException
	if errors.As(err, &cancelled) {
		return ErrImageConflict
	}
	return err
}

func (r *DynamoDBRepository) Get(ctx context.Context, jobID string) (*contracts.Job, error) {
	output, err := r.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(r.table), Key: jobKey(jobID), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return nil, err
	}
	if len(output.Item) == 0 {
		return nil, ErrNotFound
	}
	var stored storedJob
	if err := attributevalue.UnmarshalMap(output.Item, &stored); err != nil {
		return nil, err
	}
	var job contracts.Job
	if err := json.Unmarshal(stored.Payload, &job); err != nil {
		return nil, err
	}
	if job.Version != stored.Version {
		return nil, errors.New("job payload/version mismatch")
	}
	return &job, nil
}

func (r *DynamoDBRepository) Save(ctx context.Context, expectedVersion int64, job *contracts.Job) error {
	if job == nil || job.Version != expectedVersion+1 {
		return ErrVersionConflict
	}
	jobItem, err := makeJobItem(job)
	if err != nil {
		return err
	}
	reservationItem, err := makeReservationItem(job)
	if err != nil {
		return err
	}
	expected := numberValue(expectedVersion)
	items := []ddbtypes.TransactWriteItem{
		{Put: &ddbtypes.Put{
			TableName: aws.String(r.table), Item: jobItem, ConditionExpression: aws.String("version = :expected"),
			ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{":expected": expected},
		}},
		{Put: &ddbtypes.Put{
			TableName: aws.String(r.table), Item: reservationItem, ConditionExpression: aws.String("version = :expected"),
			ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{":expected": expected},
		}},
	}
	if job.QuotaReservation.State != contracts.QuotaReserved {
		// The reservation must still be reserved at this exact version. Besides
		// matching MemoryRepository, this prevents a direct Save caller from
		// settling the same quota more than once.
		items[1].Put.ConditionExpression = aws.String("version = :expected AND #state = :reserved")
		items[1].Put.ExpressionAttributeNames = map[string]string{"#state": "state"}
		items[1].Put.ExpressionAttributeValues[":reserved"] = &ddbtypes.AttributeValueMemberS{Value: string(contracts.QuotaReserved)}
		items = append(items, ddbtypes.TransactWriteItem{Update: &ddbtypes.Update{
			TableName: aws.String(r.table), Key: accountKey(job.Principal),
			UpdateExpression:    aws.String("SET reserved_units = reserved_units - :units, active_jobs = active_jobs - :one, updated_at = :now"),
			ConditionExpression: aws.String("reserved_units >= :units AND active_jobs >= :one"),
			ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{
				":one":   &ddbtypes.AttributeValueMemberN{Value: "1"},
				":units": numberValue(job.QuotaReservation.Units), ":now": numberValue(job.UpdatedAt.Unix()),
			},
		}})
	}
	_, err = r.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	var cancelled *ddbtypes.TransactionCanceledException
	if errors.As(err, &cancelled) {
		return ErrVersionConflict
	}
	return err
}

func (r *DynamoDBRepository) Due(ctx context.Context, now time.Time, limit int) ([]*contracts.Job, error) {
	if limit <= 0 {
		return []*contracts.Job{}, nil
	}
	if limit > 1000 {
		limit = 1000
	}
	output, err := r.client.Query(ctx, &dynamodb.QueryInput{
		TableName: aws.String(r.table), IndexName: aws.String(scheduleIndexName),
		KeyConditionExpression: aws.String("schedule_pk = :active AND schedule_sk <= :due"),
		ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{
			":active": &ddbtypes.AttributeValueMemberS{Value: "ACTIVE"},
			":due":    &ddbtypes.AttributeValueMemberS{Value: fmt.Sprintf("%020d", now.UnixMilli())},
		},
		Limit: aws.Int32(int32(limit)),
	})
	if err != nil {
		return nil, err
	}
	jobs := make([]*contracts.Job, 0, len(output.Items))
	for _, raw := range output.Items {
		var stored storedJob
		if err := attributevalue.UnmarshalMap(raw, &stored); err != nil {
			return nil, err
		}
		var job contracts.Job
		if err := json.Unmarshal(stored.Payload, &job); err != nil {
			return nil, err
		}
		jobs = append(jobs, &job)
	}
	return jobs, nil
}

var _ Repository = (*DynamoDBRepository)(nil)
