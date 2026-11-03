package jobs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

type fakeDynamoDB struct {
	getOutputs     []*dynamodb.GetItemOutput
	getInputs      []*dynamodb.GetItemInput
	transactInputs []*dynamodb.TransactWriteItemsInput
	transactErr    error
	queryInput     *dynamodb.QueryInput
	queryOutput    *dynamodb.QueryOutput
}

func (f *fakeDynamoDB) GetItem(_ context.Context, input *dynamodb.GetItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error) {
	f.getInputs = append(f.getInputs, input)
	if len(f.getOutputs) == 0 {
		return &dynamodb.GetItemOutput{}, nil
	}
	output := f.getOutputs[0]
	f.getOutputs = f.getOutputs[1:]
	return output, nil
}

func (f *fakeDynamoDB) TransactWriteItems(_ context.Context, input *dynamodb.TransactWriteItemsInput, _ ...func(*dynamodb.Options)) (*dynamodb.TransactWriteItemsOutput, error) {
	f.transactInputs = append(f.transactInputs, input)
	if f.transactErr != nil {
		return nil, f.transactErr
	}
	return &dynamodb.TransactWriteItemsOutput{}, nil
}

func (f *fakeDynamoDB) Query(_ context.Context, input *dynamodb.QueryInput, _ ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error) {
	f.queryInput = input
	if f.queryOutput != nil {
		return f.queryOutput, nil
	}
	return &dynamodb.QueryOutput{}, nil
}

func TestDynamoDBClientRuntimeIsolation(t *testing.T) {
	tests := []struct {
		name         string
		runtime      string
		endpoint     string
		wantEndpoint string
		wantLocal    bool
		wantError    string
	}{
		{name: "test defaults to local", runtime: "test", wantEndpoint: "http://127.0.0.1:8000", wantLocal: true},
		{name: "test accepts loopback override", runtime: " TEST ", endpoint: "http://localhost:18000", wantEndpoint: "http://localhost:18000", wantLocal: true},
		{name: "test rejects online endpoint", runtime: "test", endpoint: "https://dynamodb.ap-east-1.amazonaws.com", wantError: "回环 HTTP"},
		{name: "prod uses AWS", runtime: "prod", endpoint: "http://127.0.0.1:8000"},
		{name: "empty runtime uses AWS", endpoint: "http://127.0.0.1:8000"},
		{name: "invalid runtime rejected", runtime: "staging", wantError: "仅支持 test/prod"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("FENGSHEN_SLICER_RUNTIME", test.runtime)
			t.Setenv("DDB_ENDPOINT", test.endpoint)
			client, err := NewDynamoDBClient(aws.Config{Region: "us-east-1"})
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("error = %v, want containing %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := aws.ToString(client.Options().BaseEndpoint); got != test.wantEndpoint {
				t.Fatalf("endpoint = %q, want %q", got, test.wantEndpoint)
			}
			if test.wantLocal {
				credentials, err := client.Options().Credentials.Retrieve(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				if credentials.AccessKeyID != "x" || credentials.SecretAccessKey != "x" {
					t.Fatalf("local credentials = %q/%q", credentials.AccessKeyID, credentials.SecretAccessKey)
				}
			}
		})
	}
}

func TestDynamoCreateIsOneJobIdempotencyQuotaTransaction(t *testing.T) {
	client := &fakeDynamoDB{}
	repository, err := NewDynamoDBRepository(client, "generation-v3")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	job := testJob("ddb-job", "principal", "idem-key", "request-hash", now)
	createdJob, created, err := repository.Create(context.Background(), job, testRecord(job), testImage(job))
	if err != nil || !created || createdJob.ID != job.ID {
		t.Fatalf("DynamoDB create: created=%v job=%#v err=%v", created, createdJob, err)
	}
	if len(client.transactInputs) != 1 || len(client.transactInputs[0].TransactItems) != 5 {
		t.Fatalf("create did not use one five-item transaction: %#v", client.transactInputs)
	}
	items := client.transactInputs[0].TransactItems
	if items[0].Put == nil || items[1].Put == nil || items[2].Put == nil || items[3].Update == nil || items[4].Put == nil {
		t.Fatal("transaction is missing job/idempotency/reservation/account/image item")
	}
	for index := 0; index < 3; index++ {
		if aws.ToString(items[index].Put.TableName) != "generation-v3" || !strings.Contains(aws.ToString(items[index].Put.ConditionExpression), "attribute_not_exists") {
			t.Fatalf("unsafe conditional put at %d", index)
		}
	}
	image := items[4].Put
	if !strings.Contains(aws.ToString(image.ConditionExpression), "version = :image_expected") ||
		!strings.Contains(aws.ToString(image.ConditionExpression), "#state = :validated") ||
		image.ExpressionAttributeValues[":image_expected"].(*ddbtypes.AttributeValueMemberN).Value != "2" {
		t.Fatalf("image consumption is not atomically guarded: %#v", image)
	}
	account := items[3].Update
	if !strings.Contains(aws.ToString(account.ConditionExpression), "reserved_units <= :remaining") ||
		!strings.Contains(aws.ToString(account.UpdateExpression), "if_not_exists(reserved_units") ||
		account.ExpressionAttributeValues[":remaining"].(*ddbtypes.AttributeValueMemberN).Value != "3" {
		t.Fatalf("quota account is not atomically bounded: %#v", account)
	}
	if !strings.Contains(aws.ToString(account.ConditionExpression), "active_jobs < :job_limit") ||
		!strings.Contains(aws.ToString(account.UpdateExpression), "active_jobs = if_not_exists(active_jobs, :zero) + :one") ||
		account.ExpressionAttributeValues[":job_limit"].(*ddbtypes.AttributeValueMemberN).Value != "10" ||
		account.ExpressionAttributeValues[":one"].(*ddbtypes.AttributeValueMemberN).Value != "1" {
		t.Fatalf("job account is not atomically bounded: %#v", account)
	}
	jobItem := items[0].Put.Item
	if jobItem["schedule_pk"].(*ddbtypes.AttributeValueMemberS).Value != "ACTIVE" || jobItem["schedule_sk"] == nil {
		t.Fatal("queued job was not durably scheduled")
	}
	if len(client.getInputs) != 1 || !aws.ToBool(client.getInputs[0].ConsistentRead) {
		t.Fatal("idempotency lookup was not strongly consistent")
	}
}

func TestDynamoCreateMapsQuotaConditionAndIdempotencyConflict(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	job := testJob("ddb-job", "principal", "idem-key", "request-hash", now)
	client := &fakeDynamoDB{transactErr: &ddbtypes.TransactionCanceledException{CancellationReasons: []ddbtypes.CancellationReason{
		{}, {}, {}, {Code: aws.String("ConditionalCheckFailed")},
	}}}
	repository, _ := NewDynamoDBRepository(client, "generation-v3")
	if _, _, err := repository.Create(context.Background(), job, testRecord(job), testImage(job)); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("quota cancellation error = %v", err)
	}
	existingJob := testJob("existing", "principal", "idem-key", "different-hash", now)
	existingItem, err := makeIdempotencyItem(testRecord(existingJob))
	if err != nil {
		t.Fatal(err)
	}
	conflictClient := &fakeDynamoDB{getOutputs: []*dynamodb.GetItemOutput{{Item: existingItem}}}
	conflictRepository, _ := NewDynamoDBRepository(conflictClient, "generation-v3")
	if _, _, err := conflictRepository.Create(context.Background(), job, testRecord(job), testImage(job)); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("existing different hash error = %v", err)
	}
	if len(conflictClient.transactInputs) != 0 {
		t.Fatal("different request hash performed a quota transaction")
	}
}

func TestDynamoCreateMapsImageConditionConflict(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	job := testJob("ddb-image-conflict", "principal", "idem-key", "request-hash", now)
	client := &fakeDynamoDB{transactErr: &ddbtypes.TransactionCanceledException{CancellationReasons: []ddbtypes.CancellationReason{
		{}, {}, {}, {}, {Code: aws.String("ConditionalCheckFailed")},
	}}}
	repository, _ := NewDynamoDBRepository(client, "generation-v3")
	if _, _, err := repository.Create(context.Background(), job, testRecord(job), testImage(job)); !errors.Is(err, ErrImageConflict) {
		t.Fatalf("image cancellation error = %v", err)
	}
}

func TestDynamoTerminalSaveAndDueQuery(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	client := &fakeDynamoDB{}
	repository, _ := NewDynamoDBRepository(client, "generation-v3")
	job := testJob("ddb-job", "principal", "idem-key", "request-hash", now)
	job.Status = contracts.JobFailed
	job.Version = 2
	job.QuotaReservation.State = contracts.QuotaReleased
	job.UpdatedAt = now
	if err := repository.Save(context.Background(), 1, job); err != nil {
		t.Fatal(err)
	}
	items := client.transactInputs[0].TransactItems
	if len(items) != 3 || items[2].Update == nil || !strings.Contains(aws.ToString(items[2].Update.UpdateExpression), "reserved_units - :units") {
		t.Fatalf("terminal settlement is not atomic: %#v", items)
	}
	account := items[2].Update
	if !strings.Contains(aws.ToString(account.UpdateExpression), "active_jobs = active_jobs - :one") ||
		!strings.Contains(aws.ToString(account.ConditionExpression), "active_jobs >= :one") ||
		account.ExpressionAttributeValues[":one"].(*ddbtypes.AttributeValueMemberN).Value != "1" {
		t.Fatalf("terminal settlement did not release exactly one job slot: %#v", account)
	}
	if !strings.Contains(aws.ToString(items[1].Put.ConditionExpression), "#state = :reserved") ||
		items[1].Put.ExpressionAttributeNames["#state"] != "state" {
		t.Fatalf("quota settlement did not guard the previous reservation state: %#v", items[1].Put)
	}
	if _, err := repository.Due(context.Background(), now, 25); err != nil {
		t.Fatal(err)
	}
	if client.queryInput == nil || aws.ToString(client.queryInput.IndexName) != scheduleIndexName ||
		!strings.Contains(aws.ToString(client.queryInput.KeyConditionExpression), "schedule_sk <= :due") || aws.ToInt32(client.queryInput.Limit) != 25 {
		t.Fatalf("scheduler did not use bounded direct GSI query: %#v", client.queryInput)
	}
}

func TestDynamoCreateRejectsMismatchedRecordBeforeIO(t *testing.T) {
	client := &fakeDynamoDB{}
	repository, _ := NewDynamoDBRepository(client, "generation-v3")
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	job := testJob("ddb-job", "principal", "idem-key", "request-hash", now)
	record := testRecord(job)
	record.JobID = "another-job"
	if _, _, err := repository.Create(context.Background(), job, record, testImage(job)); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("mismatched create record error = %v", err)
	}
	if len(client.getInputs) != 0 || len(client.transactInputs) != 0 {
		t.Fatal("invalid create performed DynamoDB I/O")
	}
}

func TestDynamoJSONRoundTripPreservesEmptySlicesDuringTransition(t *testing.T) {
	now := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)
	job := testJob("round-trip", "principal", "idem-key", "request-hash", now)
	job.Materials = []contracts.Material{}
	job.Artifacts = []contracts.Artifact{}
	item, err := makeJobItem(job)
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeDynamoDB{getOutputs: []*dynamodb.GetItemOutput{{Item: item}}}
	repository, _ := NewDynamoDBRepository(client, "generation-v3")
	updated, err := Mutate(context.Background(), repository, job.ID, now, func(next *contracts.Job) error {
		next.Status = contracts.JobRefining
		next.RefinementAttempts = 1
		return nil
	})
	if err != nil {
		t.Fatalf("queued transition after DynamoDB JSON round-trip: %v", err)
	}
	if updated.Materials == nil || updated.Artifacts == nil {
		t.Fatal("deep copy changed allocated empty slices to nil")
	}
	if len(client.transactInputs) != 1 {
		t.Fatal("valid round-trip transition did not reach the CAS save")
	}
}

func TestDynamoTTLOnlyExpiresSettledTerminalRecords(t *testing.T) {
	now := time.Date(2026, 6, 3, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		status     contracts.JobStatus
		quota      contracts.QuotaState
		submission contracts.SubmissionState
		settled    bool
	}{
		{"queued", contracts.JobQueued, contracts.QuotaReserved, contracts.SubmissionNone, false},
		{"submitting", contracts.JobSubmitting, contracts.QuotaReserved, contracts.SubmissionInFlight, false},
		{"running", contracts.JobRunning, contracts.QuotaReserved, contracts.SubmissionAccepted, false},
		{"cancel requested", contracts.JobCancelRequested, contracts.QuotaReserved, contracts.SubmissionAccepted, false},
		{"unknown submission review", contracts.JobNeedsReview, contracts.QuotaReserved, contracts.SubmissionUnknown, false},
		{"inconsistent failed reservation", contracts.JobFailed, contracts.QuotaReserved, contracts.SubmissionNotAccepted, false},
		{"succeeded consumed", contracts.JobSucceeded, contracts.QuotaConsumed, contracts.SubmissionAccepted, true},
		{"failed released", contracts.JobFailed, contracts.QuotaReleased, contracts.SubmissionNotAccepted, true},
		{"cancelled released", contracts.JobCancelled, contracts.QuotaReleased, contracts.SubmissionAccepted, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, offset := range []time.Duration{-time.Second, 0, time.Second} {
				job := testJob("ttl-job", "principal", "idem-key", "request-hash", now)
				job.Status = test.status
				job.QuotaReservation.State = test.quota
				job.SubmissionState = test.submission
				job.RetainUntil = now.Add(offset)
				jobItem, err := makeJobItem(job)
				if err != nil {
					t.Fatal(err)
				}
				reservationItem, err := makeReservationItem(job)
				if err != nil {
					t.Fatal(err)
				}
				for name, item := range map[string]map[string]ddbtypes.AttributeValue{"job": jobItem, "reservation": reservationItem} {
					ttl, exists := item["settled_ttl"]
					if exists != test.settled {
						t.Fatalf("%s ttl presence at retention offset %s = %v, want %v", name, offset, exists, test.settled)
					}
					if test.settled {
						want := numberValue(job.RetainUntil.Add(30 * 24 * time.Hour).Unix()).(*ddbtypes.AttributeValueMemberN).Value
						if ttl.(*ddbtypes.AttributeValueMemberN).Value != want {
							t.Fatalf("%s ttl = %s, want %s", name, ttl.(*ddbtypes.AttributeValueMemberN).Value, want)
						}
					}
				}
				idempotencyItem, err := makeIdempotencyItem(testRecord(job))
				if err != nil {
					t.Fatal(err)
				}
				if _, exists := idempotencyItem["settled_ttl"]; exists {
					t.Fatal("persistent idempotency tombstone received a TTL")
				}
				if test.status == contracts.JobNeedsReview {
					if _, scheduled := jobItem["schedule_pk"]; scheduled {
						t.Fatal("needs_review record was made automatically schedulable")
					}
				}
			}
		})
	}
}

func TestDynamoIdempotentReplayDoesNotWriteOrRotateToken(t *testing.T) {
	now := time.Date(2026, 6, 4, 0, 0, 0, 0, time.UTC)
	existing := testJob("existing-job", "principal", "idem-key", "request-hash", now)
	existing.AccessTokenHash = strings.Repeat("01", 32)
	existingItem, err := makeJobItem(existing)
	if err != nil {
		t.Fatal(err)
	}
	idempotencyItem, err := makeIdempotencyItem(testRecord(existing))
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeDynamoDB{getOutputs: []*dynamodb.GetItemOutput{{Item: idempotencyItem}, {Item: existingItem}}}
	repository, _ := NewDynamoDBRepository(client, "generation-v3")
	candidate := testJob(existing.ID, existing.Principal, existing.IdempotencyKey, existing.RequestHash, now.Add(time.Second))
	candidate.AccessTokenHash = existing.AccessTokenHash
	returned, created, err := repository.Create(context.Background(), candidate, testRecord(candidate), testImage(candidate))
	if err != nil || created {
		t.Fatalf("idempotent replay: created=%v err=%v", created, err)
	}
	if returned.ID != existing.ID || returned.Version != existing.Version || returned.AccessTokenHash != existing.AccessTokenHash ||
		!returned.CreatedAt.Equal(existing.CreatedAt) || !returned.UpdatedAt.Equal(existing.UpdatedAt) {
		t.Fatalf("idempotent replay mutated job metadata: %#v", returned)
	}
	if len(client.transactInputs) != 0 || len(client.getInputs) != 2 {
		t.Fatalf("idempotent replay performed writes or extra reads: writes=%d reads=%d", len(client.transactInputs), len(client.getInputs))
	}

	conflictClient := &fakeDynamoDB{getOutputs: []*dynamodb.GetItemOutput{{Item: idempotencyItem}, {Item: existingItem}}}
	conflictRepository, _ := NewDynamoDBRepository(conflictClient, "generation-v3")
	candidate.AccessTokenHash = strings.Repeat("cd", 32)
	if _, _, err := conflictRepository.Create(context.Background(), candidate, testRecord(candidate), testImage(candidate)); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("different token replay error = %v", err)
	}
	if len(conflictClient.transactInputs) != 0 {
		t.Fatal("different token replay rotated the credential")
	}
}
