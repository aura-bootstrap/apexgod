package testsupport

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/internal/api"
	"fengshen-slicer/generation_server/internal/artifacts"
	"fengshen-slicer/generation_server/internal/images"
	"fengshen-slicer/generation_server/internal/jobs"
	"fengshen-slicer/generation_server/internal/provider"
	"fengshen-slicer/generation_server/internal/provider/deepseek"
	"fengshen-slicer/generation_server/internal/provider/minimaxh3"
	"fengshen-slicer/generation_server/internal/worker"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

type TestContext interface {
	Helper()
	Fatal(...any)
	Fatalf(string, ...any)
	Cleanup(func())
}

type SecretStore interface {
	GetSecretValue(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
}

type AuthorizationInvoker interface {
	InvokeGenerationAuth(context.Context, []byte) ([]byte, error)
}

type faultDynamoDB struct {
	delegate jobs.DynamoDBAPI
	mu       sync.Mutex
	err      error
}

func (d *faultDynamoDB) failure() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.err
}

func (d *faultDynamoDB) GetItem(ctx context.Context, input *dynamodb.GetItemInput, options ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error) {
	if err := d.failure(); err != nil {
		return nil, err
	}
	return d.delegate.GetItem(ctx, input, options...)
}

func (d *faultDynamoDB) TransactWriteItems(ctx context.Context, input *dynamodb.TransactWriteItemsInput, options ...func(*dynamodb.Options)) (*dynamodb.TransactWriteItemsOutput, error) {
	if err := d.failure(); err != nil {
		return nil, err
	}
	return d.delegate.TransactWriteItems(ctx, input, options...)
}

func (d *faultDynamoDB) Query(ctx context.Context, input *dynamodb.QueryInput, options ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error) {
	if err := d.failure(); err != nil {
		return nil, err
	}
	return d.delegate.Query(ctx, input, options...)
}

func (d *faultDynamoDB) SetError(err error) {
	d.mu.Lock()
	d.err = err
	d.mu.Unlock()
}

type lambdaInvoker struct {
	authorization AuthorizationInvoker
}

func (i lambdaInvoker) Invoke(ctx context.Context, input *lambda.InvokeInput, _ ...func(*lambda.Options)) (*lambda.InvokeOutput, error) {
	if input == nil || input.FunctionName == nil || *input.FunctionName != "generation-auth-test" {
		return nil, fmt.Errorf("unexpected generation authorization function")
	}
	payload, err := i.authorization.InvokeGenerationAuth(ctx, input.Payload)
	if err != nil {
		return nil, err
	}
	return &lambda.InvokeOutput{Payload: payload}, nil
}

type loopbackStore struct {
	*artifacts.MemoryStore
	baseURL func() string

	mu      sync.Mutex
	readErr error
	putErr  error
}

func (s *loopbackStore) Put(ctx context.Context, key string, reader io.Reader) (artifacts.ObjectMetadata, error) {
	s.mu.Lock()
	err := s.putErr
	s.mu.Unlock()
	if err != nil {
		return artifacts.ObjectMetadata{}, err
	}
	return s.MemoryStore.Put(ctx, key, reader)
}

func (s *loopbackStore) ReadObject(ctx context.Context, key string, maxBytes int64) ([]byte, artifacts.ObjectMetadata, error) {
	s.mu.Lock()
	err := s.readErr
	s.mu.Unlock()
	if err != nil {
		return nil, artifacts.ObjectMetadata{}, err
	}
	return s.MemoryStore.ReadObject(ctx, key, maxBytes)
}

func (s *loopbackStore) SetReadError(err error) {
	s.mu.Lock()
	s.readErr = err
	s.mu.Unlock()
}

func (s *loopbackStore) SetPutError(err error) {
	s.mu.Lock()
	s.putErr = err
	s.mu.Unlock()
}

func (s *loopbackStore) rewrite(path, rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "memory" {
		return "", fmt.Errorf("invalid memory signed URL")
	}
	return s.baseURL() + path + "?" + parsed.RawQuery, nil
}

func (s *loopbackStore) PresignPut(ctx context.Context, key string, size int64, sha256 string, ttl time.Duration) (artifacts.UploadAuthorization, error) {
	authorization, err := s.MemoryStore.PresignPut(ctx, key, size, sha256, ttl)
	if err != nil {
		return artifacts.UploadAuthorization{}, err
	}
	authorization.URL, err = s.rewrite("/signed/upload", authorization.URL)
	return authorization, err
}

func (s *loopbackStore) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	rawURL, err := s.MemoryStore.PresignGet(ctx, key, ttl)
	if err != nil {
		return "", err
	}
	return s.rewrite("/signed/artifact", rawURL)
}

type recordingDispatcher struct {
	mu   sync.Mutex
	jobs []string
}

func (d *recordingDispatcher) Dispatch(_ context.Context, jobID string) error {
	d.mu.Lock()
	d.jobs = append(d.jobs, jobID)
	d.mu.Unlock()
	return nil
}

type controlledFaceValidator struct {
	harness *Harness
	local   *images.OpenCVFaceValidator
}

func (v controlledFaceValidator) ValidateFace(ctx context.Context, data []byte) error {
	v.harness.mu.Lock()
	forced, err := v.harness.faceForced, v.harness.faceError
	v.harness.mu.Unlock()
	if forced {
		return err
	}
	return v.local.ValidateFace(ctx, data)
}

func (v controlledFaceValidator) FaceDetectionStatus() images.FaceDetectionStatus {
	return v.local.FaceDetectionStatus()
}

type Harness struct {
	Repository *jobs.DynamoDBRepository
	Store      *loopbackStore
	Upstreams  *Upstreams
	HTTP       *httptest.Server

	mu         sync.Mutex
	now        time.Time
	faceError  error
	faceForced bool
	worker     *worker.Worker
	dispatcher *recordingDispatcher
	registry   *provider.Registry
	dynamoDB   *faultDynamoDB
	resolvers  struct {
		deepSeek *deepseek.SecretsManagerResolver
		miniMax  *minimaxh3.SecretsManagerResolver
	}
}

func NewHarness(t TestContext, authorization AuthorizationInvoker, secrets SecretStore, upstreams *Upstreams) *Harness {
	t.Helper()
	if authorization == nil || secrets == nil || upstreams == nil {
		t.Fatal("generation harness requires billing authorization, secrets and upstreams")
	}
	endpoint := strings.TrimSpace(os.Getenv("DDB_ENDPOINT"))
	if endpoint == "" {
		t.Fatal("DDB_ENDPOINT must point to the running DynamoDB Local container")
	}
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx,
		config.WithRegion("us-east-1"),
		config.WithBaseEndpoint(endpoint),
		config.WithCredentialsProvider(aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "x", SecretAccessKey: "x"}, nil
		})),
	)
	if err != nil {
		t.Fatal(err)
	}
	client := dynamodb.NewFromConfig(cfg)
	table := fmt.Sprintf("generation_v3_%d", time.Now().UnixNano())
	_, err = client.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(table),
		AttributeDefinitions: []ddbtypes.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: ddbtypes.ScalarAttributeTypeS},
			{AttributeName: aws.String("sk"), AttributeType: ddbtypes.ScalarAttributeTypeS},
			{AttributeName: aws.String("schedule_pk"), AttributeType: ddbtypes.ScalarAttributeTypeS},
			{AttributeName: aws.String("schedule_sk"), AttributeType: ddbtypes.ScalarAttributeTypeS},
		},
		KeySchema: []ddbtypes.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash},
			{AttributeName: aws.String("sk"), KeyType: ddbtypes.KeyTypeRange},
		},
		GlobalSecondaryIndexes: []ddbtypes.GlobalSecondaryIndex{{
			IndexName: aws.String("schedule-index"),
			KeySchema: []ddbtypes.KeySchemaElement{
				{AttributeName: aws.String("schedule_pk"), KeyType: ddbtypes.KeyTypeHash},
				{AttributeName: aws.String("schedule_sk"), KeyType: ddbtypes.KeyTypeRange},
			},
			Projection: &ddbtypes.Projection{ProjectionType: ddbtypes.ProjectionTypeAll},
		}},
		BillingMode: ddbtypes.BillingModePayPerRequest,
	})
	if err != nil {
		t.Fatalf("create generation table: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = client.DeleteTable(cleanupCtx, &dynamodb.DeleteTableInput{TableName: aws.String(table)})
	})
	dynamoDB := &faultDynamoDB{delegate: client}
	repository, err := jobs.NewDynamoDBRepository(dynamoDB, table)
	if err != nil {
		t.Fatal(err)
	}
	h := &Harness{
		Repository: repository, Upstreams: upstreams, now: time.Now().UTC(),
		dispatcher: &recordingDispatcher{}, registry: provider.NewRegistry(), dynamoDB: dynamoDB,
	}
	h.Store = &loopbackStore{MemoryStore: artifacts.NewMemoryStore(), baseURL: func() string { return h.HTTP.URL }}
	h.Store.SetClock(h.Now)
	localFaces, err := images.NewOpenCVFaceValidator()
	if err != nil {
		t.Fatal(err)
	}
	faces := controlledFaceValidator{harness: h, local: localFaces}
	imageService, err := images.NewService(h.Store, images.NewJobRepository(repository), faces, images.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	imageService.SetClock(h.Now)
	authorizer, err := api.NewLambdaAuthorizer(lambdaInvoker{authorization: authorization}, "generation-auth-test")
	if err != nil {
		t.Fatal(err)
	}
	apiServer, err := api.NewServer(repository, authorizer, h.Store, imageService, h.dispatcher)
	if err != nil {
		t.Fatal(err)
	}
	apiServer.SetClockAndRandom(h.Now, nil)
	h.HTTP = httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/signed/upload":
			h.serveUpload(response, request)
		case "/signed/artifact":
			h.serveArtifact(response, request)
		default:
			apiServer.ServeHTTP(response, request)
		}
	}))
	t.Cleanup(h.HTTP.Close)
	h.resolvers.deepSeek, err = deepseek.NewSecretsManagerResolver(secrets)
	if err != nil {
		t.Fatal(err)
	}
	h.resolvers.miniMax, err = minimaxh3.NewSecretsManagerResolver(secrets)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.registry.RegisterFactory(minimaxh3.Name, func(snapshot contracts.ExecutionSnapshot) (contracts.Provider, error) {
		return minimaxh3.New(minimaxh3.Config{
			Execution: snapshot.MiniMax, SecretResolver: h.resolvers.miniMax, ImageStore: h.Store,
			HTTPClient: upstreams.MiniMaxClient(), ArtifactHTTPClient: upstreams.MiniMaxClient(),
		})
	}); err != nil {
		t.Fatal(err)
	}
	h.RebuildWorker(t)
	return h
}

func (h *Harness) serveUpload(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPut {
		response.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(request.Body, 16<<20))
	if err != nil {
		response.WriteHeader(http.StatusBadRequest)
		return
	}
	headers := make(map[string]string, len(request.Header)+1)
	for name, values := range request.Header {
		headers[strings.ToLower(name)] = strings.Join(values, ",")
	}
	headers["content-length"] = fmt.Sprintf("%d", request.ContentLength)
	if _, err := h.Store.UploadURL("memory://upload?"+request.URL.RawQuery, body, headers); err != nil {
		response.WriteHeader(http.StatusBadRequest)
		return
	}
	response.WriteHeader(http.StatusOK)
}

func (h *Harness) serveArtifact(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		response.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := h.Store.OpenURL("memory://artifact?" + request.URL.RawQuery)
	if err != nil {
		response.WriteHeader(http.StatusNotFound)
		return
	}
	response.Header().Set("Content-Type", "application/octet-stream")
	_, _ = response.Write(body)
}

func (h *Harness) URL() string { return h.HTTP.URL }

func (h *Harness) Now() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *Harness) Advance(duration time.Duration) {
	h.mu.Lock()
	h.now = h.now.Add(duration)
	h.mu.Unlock()
}

func (h *Harness) RejectFaces(code contracts.ErrorCode) {
	h.mu.Lock()
	h.faceForced = true
	h.faceError = &contracts.Error{Code: code, Message: "test face rejection"}
	h.mu.Unlock()
}

func (h *Harness) AcceptFaces() {
	h.mu.Lock()
	h.faceForced = true
	h.faceError = nil
	h.mu.Unlock()
}

func (h *Harness) SetDynamoDBError(err error) {
	h.dynamoDB.SetError(err)
}

func (h *Harness) RebuildWorker(t TestContext) {
	t.Helper()
	implementation, err := worker.New(h.Repository, h.registry, h.Store, func(snapshot contracts.ExecutionSnapshot) (contracts.TextRefiner, error) {
		return deepseek.New(deepseek.Config{
			Execution: snapshot.DeepSeek, SecretResolver: h.resolvers.deepSeek,
			HTTPClient: h.Upstreams.DeepSeekClient(), MaxAttempts: 1,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	implementation.SetClockAndRandom(h.Now, nil)
	h.worker = implementation
}

func (h *Harness) Process(ctx context.Context, jobID string) error {
	return h.worker.Process(ctx, jobID)
}

func (h *Harness) Job(ctx context.Context, jobID string) *contracts.Job {
	job, err := h.Repository.Get(ctx, jobID)
	if err != nil {
		return nil
	}
	return job
}

func (h *Harness) Dispatches() []string {
	h.dispatcher.mu.Lock()
	defer h.dispatcher.mu.Unlock()
	return append([]string(nil), h.dispatcher.jobs...)
}
