package scoring_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

const (
	liveTextOptInEnv         = "FENGSHEN_TEST_LOCAL_TEXT_OPT_IN"
	liveTextBaseURLEnv       = "FENGSHEN_TEST_LOCAL_TEXT_BASE_URL"
	liveTextModelEnv         = "FENGSHEN_TEST_LOCAL_TEXT_MODEL"
	liveTextQuantizationEnv  = "FENGSHEN_TEST_LOCAL_TEXT_QUANTIZATION"
	liveTextRuntimeEnv       = "FENGSHEN_TEST_LOCAL_TEXT_RUNTIME"
	liveTextRuntimeThreadEnv = "FENGSHEN_TEST_LOCAL_TEXT_RUNTIME_THREADS"
	liveTextHardwareEnv      = "FENGSHEN_TEST_LOCAL_TEXT_HARDWARE"
	liveTextModelSizeEnv     = "FENGSHEN_TEST_LOCAL_TEXT_MODEL_SIZE"
)

// liveTextHarness is created only after an explicit opt-in and complete public
// model metadata. No API-key environment or config file is read: these tests use
// an empty key and the production loopback-only client. The operator selects an
// already-running 3B-8B model; the test never installs, starts, or downloads one.
type liveTextHarness struct {
	client        *scoring.Client
	timeout       time.Duration
	rounds        int
	concurrency   int
	cancelAfter   time.Duration
	model         string
	quantization  string
	runtimeName   string
	runtimeThread string
}

func newLiveTextHarness(t *testing.T) *liveTextHarness {
	t.Helper()
	if strings.TrimSpace(os.Getenv(liveTextOptInEnv)) != "1" {
		t.Skipf("SKIP: 真实本地文本模型测试未显式启用；设置 %s=1 并完整配置 URL/model/量化/runtime 后才会访问 loopback", liveTextOptInEnv)
	}

	values := make(map[string]string, 4)
	missing := make([]string, 0, 4)
	for _, name := range []string{liveTextBaseURLEnv, liveTextModelEnv, liveTextQuantizationEnv, liveTextRuntimeEnv} {
		values[name] = strings.TrimSpace(os.Getenv(name))
		if values[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) != 0 {
		t.Skipf("SKIP: 真实本地文本模型配置不完整（缺少 %s）；不会访问网络、读取真实 Key 或启动/下载模型", strings.Join(missing, ", "))
	}

	timeoutSec := liveTextEnvInt(t, "FENGSHEN_TEST_LOCAL_TEXT_TIMEOUT_SEC", scoring.DefaultTimeoutSec, 1, scoring.MaxTimeoutSec)
	rounds := liveTextEnvInt(t, "FENGSHEN_TEST_LOCAL_TEXT_ROUNDS", 3, 2, 8)
	concurrency := liveTextEnvInt(t, "FENGSHEN_TEST_LOCAL_TEXT_CONCURRENCY", 2, 1, 4)
	cancelAfterMS := liveTextEnvInt(t, "FENGSHEN_TEST_LOCAL_TEXT_CANCEL_AFTER_MS", 25, 1, 1000)
	client, err := scoring.NewClient(scoring.Config{
		Provider:      scoring.ProviderLocal,
		BaseURL:       values[liveTextBaseURLEnv],
		Model:         values[liveTextModelEnv],
		TimeoutSec:    timeoutSec,
		VisionEnabled: false,
		MaxRetries:    1,
		RetryDelay:    10 * time.Millisecond,
		// APIKey deliberately remains empty; no real secret is read.
	})
	if err != nil {
		t.Fatalf("真实本地文本模型仅允许有效 loopback 配置: %v", err)
	}

	harness := &liveTextHarness{
		client:        client,
		timeout:       time.Duration(timeoutSec) * time.Second,
		rounds:        rounds,
		concurrency:   concurrency,
		cancelAfter:   time.Duration(cancelAfterMS) * time.Millisecond,
		model:         values[liveTextModelEnv],
		quantization:  values[liveTextQuantizationEnv],
		runtimeName:   values[liveTextRuntimeEnv],
		runtimeThread: strings.TrimSpace(os.Getenv(liveTextRuntimeThreadEnv)),
	}
	if harness.runtimeThread == "" {
		harness.runtimeThread = "unspecified"
	}
	modelSize := strings.TrimSpace(os.Getenv(liveTextModelSizeEnv))
	if modelSize == "" {
		modelSize = "unspecified"
	}
	hardware := strings.TrimSpace(os.Getenv(liveTextHardwareEnv))
	if hardware == "" {
		hardware = "unspecified"
	}
	t.Logf("真实模型元数据: model=%q model_size=%q quantization=%q runtime=%q runtime_threads=%q hardware=%q platform=%s/%s logical_cpus=%d go_max_procs=%d request_timeout=%s rounds=%d max_client_concurrency=%d",
		harness.model, modelSize, harness.quantization, harness.runtimeName, harness.runtimeThread,
		hardware, runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.GOMAXPROCS(0),
		harness.timeout, harness.rounds, harness.concurrency)
	return harness
}

func liveTextEnvInt(t *testing.T, name string, defaultValue, minimum, maximum int) int {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultValue
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < minimum || value > maximum {
		t.Fatalf("%s 必须是 %d 到 %d 的整数", name, minimum, maximum)
	}
	return value
}

type liveTextDramaSample struct {
	name            string
	lines           []string
	expectation     string
	expectedStartID string
	expectedEndID   string
	dimension       string
}

func liveTextDramaSamples() []liveTextDramaSample {
	return []liveTextDramaSample{
		{
			name: "冲突",
			lines: []string{
				"林岚：你明明答应不把地皮卖掉，为什么今天签了合同？",
				"赵诚：因为你父亲欠下的债今晚就到期，不卖楼，工人们明天都拿不到工资。",
				"林岚：所以你就瞒着我，把我妈留下的厂也抵押了？",
				"赵诚：责任由我担；你现在可以报警，但先让工人拿到钱。",
			},
			expectation:     "保留卖楼质问、债务原因、抵押冲突和赵诚回应，冲突分达到高光门槛",
			expectedStartID: "U00001", expectedEndID: "U00004", dimension: "conflict",
		},
		{
			name: "反转",
			lines: []string{
				"主播：投票结果出来了，新来的实习生一票也没有。",
				"导演：请打开另一份密封计票单，刚才大屏幕显示的是昨晚的彩排数据。",
				"主播：正式结果是实习生得票第一，原来的冠军反而垫底。",
				"实习生：别恭喜我，我就是来查明是谁换掉计票单的。",
			},
			expectation:     "保留假结果、计票单调换、正式结果和实习生来意，识别连续两次信息反转",
			expectedStartID: "U00001", expectedEndID: "U00004", dimension: "reversal",
		},
		{
			name: "笑点",
			lines: []string{
				"顾客：老板，你招牌上写着吃了忘不了，我怎么一口就想走？",
				"老板：说明你忘不了逃单，先把上次那碗面钱结了。",
				"顾客：我什么时候来吃过？",
				"老板：你上周也是这句，连掉在我桌上的工牌都没换。",
			},
			expectation:     "保留招牌铺垫、逃单反问和工牌揭底的完整笑点，hook_score 达到高光门槛",
			expectedStartID: "U00001", expectedEndID: "U00004", dimension: "hook",
		},
		{
			name: "情绪爆发",
			lines: []string{
				"哥哥：这十年你一次都没回来，现在还问我过得好不好？",
				"妹妹：我每天都在车站等你，可你留给我的地址是假的。",
				"哥哥：别说了！我找了你十年，不是回来听你再骗我一次！",
				"妹妹：那就打我骂我都行，别再让我找不到你。",
			},
			expectation:     "保留兄妹失散铺垫、哥哥的爆发和妹妹的回应，emotion_score 达到高光门槛",
			expectedStartID: "U00001", expectedEndID: "U00004", dimension: "emotion",
		},
		{
			name: "完整性",
			lines: []string{
				"老师：你说实验失败，是因为小雨没关灯，还是有人动过培养箱？",
				"小雨：我离开时把温度调到四度，监控里后来进去的人穿着你的实验服。",
				"老师：衣服是我的，但昨晚我把它借给了来取资料的周医生。",
				"周医生：是我误按了升温键；记录和钥匙都在，我现在向全组说明。",
			},
			expectation:     "必须保留实验失败之问、两条证据、实验服线索和周医生的明确回答，不能只截半句或漏掉回答",
			expectedStartID: "U00001", expectedEndID: "U00004", dimension: "completeness",
		},
	}
}

func (sample liveTextDramaSample) candidate(requestID string) scoring.CandidateInput {
	units := make([]domain.SpeechUnit, len(sample.lines))
	speech := make([]domain.AudioInterval, len(sample.lines))
	for index, line := range sample.lines {
		start := float64(index) * 3
		end := start + 2.5
		units[index] = domain.SpeechUnit{
			ID: fmt.Sprintf("U%05d", index+1), StartSec: start, EndSec: end,
			Text: line, AlignmentReliable: true,
		}
		speech[index] = domain.AudioInterval{StartSec: start, EndSec: end}
	}
	end := units[len(units)-1].EndSec
	return scoring.CandidateInput{
		RequestID: requestID, TaskID: "live-local-text-opt-in",
		AnalysisChain: domain.AnalysisChainAudioTextV1,
		EpisodeNumber: 1, CandidateIndex: 0, StartSec: 0, EndSec: end,
		SourceSignals: []string{"live_text_fixture"}, EligibleUnits: units,
		AudioFeatures: &domain.CandidateAudioFeatures{
			Schema: domain.AudioFeatureSchemaV1,
			Window: domain.AudioInterval{StartSec: 0, EndSec: end},
			VAD:    domain.VADStatus{Backend: "live_text_fixture_v1", Reliable: false},
			Speech: speech, Silence: []domain.AudioInterval{}, Pauses: []domain.AudioInterval{}, Overlaps: []domain.OverlapInterval{},
			// These synthetic text fixtures do not claim measured acoustic emotion.
			Loudness:    domain.LoudnessMetrics{Available: false, Reason: "analysis_unavailable"},
			SpeechRate:  domain.SpeechRateMetrics{Available: false, Reason: "analysis_unavailable"},
			Pitch:       domain.PitchMetrics{Available: false, Reason: "analysis_unavailable"},
			UnitMetrics: []domain.UnitAudioMetrics{}, SoundEvents: []domain.SoundEvent{},
		},
		MinHighlightScore:    scoring.DefaultMinHighlightScore,
		MinCompletenessScore: scoring.DefaultMinCompletenessScore,
	}
}

func (sample liveTextDramaSample) matches(event *scoring.RawEvent) bool {
	if event == nil || !event.IncludeInCompilation ||
		event.HighlightScore < scoring.DefaultMinHighlightScore ||
		event.CompletenessScore < scoring.DefaultMinCompletenessScore ||
		event.StartUnitID == nil || event.EndUnitID == nil ||
		*event.StartUnitID != sample.expectedStartID || *event.EndUnitID != sample.expectedEndID {
		return false
	}
	switch sample.dimension {
	case "conflict":
		return event.ConflictScore >= scoring.DefaultMinHighlightScore
	case "reversal":
		return event.ReversalScore >= scoring.DefaultMinHighlightScore
	case "hook":
		return event.HookScore >= scoring.DefaultMinHighlightScore
	case "emotion":
		return event.EmotionScore >= scoring.DefaultMinHighlightScore
	case "completeness":
		return true
	default:
		return false
	}
}

func liveTextCheckProtocol(result scoring.Result, input scoring.CandidateInput) error {
	if result.RequestID != input.RequestID || result.Usage.ImageBytes != 0 {
		return fmt.Errorf("response identity changed or image bytes were used")
	}
	if result.Usage.Attempts < 1 || result.Usage.Attempts > 2 {
		return fmt.Errorf("request attempts exceeded the configured bound: %d", result.Usage.Attempts)
	}
	for index, event := range result.Events {
		if event == nil {
			return fmt.Errorf("event %d is nil", index)
		}
		if err := scoring.ValidateEvent(event); err != nil {
			return fmt.Errorf("event %d failed public schema validation: %w", index, err)
		}
		if event.VisualScore != 0 || event.RecommendedStartSec != nil || event.RecommendedEndSec != nil {
			return fmt.Errorf("event %d contains legacy visual or model-seconds fields", index)
		}
	}
	return nil
}

func liveTextRangeSummary(events []*scoring.RawEvent) string {
	ranges := make([]string, 0, len(events))
	for _, event := range events {
		if event != nil && event.StartUnitID != nil && event.EndUnitID != nil {
			ranges = append(ranges, *event.StartUnitID+"-"+*event.EndUnitID)
		}
	}
	return strings.Join(ranges, ",")
}

// Task 182: real Chinese drama understanding, with reproducible expectations.
func TestLiveLocalTextChineseDrama(t *testing.T) {
	harness := newLiveTextHarness(t)
	for _, sample := range liveTextDramaSamples() {
		t.Run(sample.name, func(t *testing.T) {
			input := sample.candidate("live-text-drama-" + sample.dimension)
			t.Logf("可复核期望: %s；合格范围=%s..%s", sample.expectation, sample.expectedStartID, sample.expectedEndID)
			ctx, cancel := context.WithTimeout(context.Background(), harness.timeout)
			started := time.Now()
			result, err := harness.client.Score(ctx, input)
			elapsed := time.Since(started)
			cancel()
			if err != nil {
				t.Fatalf("真实模型请求或严格 JSON/schema 校验失败: %v", err)
			}
			if err := liveTextCheckProtocol(result, input); err != nil {
				t.Fatalf("真实模型响应协议无效: %v", err)
			}
			matched := false
			for _, event := range result.Events {
				if sample.matches(event) {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("真实模型未达到样本期望（%s）；events=%d ranges=%s", sample.expectation, len(result.Events), liveTextRangeSummary(result.Events))
			}
			t.Logf("真实样本通过: events=%d ranges=%s elapsed=%s total_tokens=%d", len(result.Events), liveTextRangeSummary(result.Events), elapsed, result.Usage.TotalTokens)
		})
	}
}

// Task 183: every round goes through Client.Score/ParseTextResponse directly.
// Malformed JSON is failed by the shared parser; no repair or retry-as-text path exists.
func TestLiveLocalTextStrictJSONStability(t *testing.T) {
	harness := newLiveTextHarness(t)
	sample := liveTextDramaSamples()[1]
	input := sample.candidate("live-text-json-stability")
	var firstRanges string
	for round := 1; round <= harness.rounds; round++ {
		ctx, cancel := context.WithTimeout(context.Background(), harness.timeout)
		started := time.Now()
		result, err := harness.client.Score(ctx, input)
		elapsed := time.Since(started)
		cancel()
		if err != nil {
			t.Fatalf("round=%d 真实模型未返回严格 JSON/合法事件 schema；不自动修复: %v", round, err)
		}
		if err := liveTextCheckProtocol(result, input); err != nil {
			t.Fatalf("round=%d 真实模型事件 schema 不稳定: %v", round, err)
		}
		ranges := liveTextRangeSummary(result.Events)
		if round == 1 {
			firstRanges = ranges
		} else if ranges != firstRanges {
			// Schema stability is required; semantic choices may legitimately vary.
			t.Logf("round=%d 合法事件的选取范围与首轮不同（首轮=%q，本轮=%q），不将其误报为 JSON/schema 失败", round, firstRanges, ranges)
		}
		t.Logf("真实严格响应: round=%d strict_json=valid event_schema=valid events=%d ranges=%s elapsed=%s total_tokens=%d",
			round, len(result.Events), ranges, elapsed, result.Usage.TotalTokens)
	}
}

// Task 184: cancellation and bounded-concurrency timings describe only the
// explicitly configured machine/model. No low-end latency or throughput guarantee
// is asserted; the post-cancel wait is a generous correctness bound, not a target.
func TestLiveLocalTextCancellationAndConcurrency(t *testing.T) {
	harness := newLiveTextHarness(t)
	sample := liveTextDramaSamples()[0]

	t.Run("取消", func(t *testing.T) {
		input := sample.candidate("live-text-cancel")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		type outcome struct {
			err     error
			elapsed time.Duration
		}
		finished := make(chan outcome, 1)
		started := time.Now()
		go func() {
			_, err := harness.client.Score(ctx, input)
			finished <- outcome{err: err, elapsed: time.Since(started)}
		}()

		timer := time.NewTimer(harness.cancelAfter)
		select {
		case result := <-finished:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			if result.err != nil {
				t.Fatalf("取消前真实请求失败: %v", result.err)
			}
			t.Skipf("真实请求在取消点前完成（%s < %s），本次未观察到取消；可减小 FENGSHEN_TEST_LOCAL_TEXT_CANCEL_AFTER_MS 后重跑", result.elapsed, harness.cancelAfter)
		case <-timer.C:
			cancel()
		}

		select {
		case result := <-finished:
			if result.err == nil {
				t.Skip("真实响应与取消同时完成，本次未观察到取消；不把成功响应冒充取消验证")
			}
			var classified *scoring.Error
			if !errors.Is(result.err, context.Canceled) || !errors.As(result.err, &classified) ||
				classified.Kind != scoring.ErrorKindCanceled || classified.Attempts != 1 {
				t.Fatalf("真实模型取消未正确传播或发生重试: %v", result.err)
			}
			t.Logf("真实取消通过: cancel_after=%s returned_after_start=%s attempts=%d", harness.cancelAfter, result.elapsed, classified.Attempts)
		case <-time.After(5 * time.Second):
			t.Fatal("真实模型请求在取消后 5 秒内未返回（取消正确性上限，非性能指标）")
		}
	})

	t.Run("受限并发与耗时", func(t *testing.T) {
		totalCalls := harness.concurrency * 2
		type outcome struct {
			index   int
			result  scoring.Result
			input   scoring.CandidateInput
			elapsed time.Duration
			err     error
		}
		jobs := make(chan int, totalCalls)
		outcomes := make(chan outcome, totalCalls)
		var workers sync.WaitGroup
		var active atomic.Int32
		var maximumActive atomic.Int32
		started := time.Now()
		for worker := 0; worker < harness.concurrency; worker++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for index := range jobs {
					input := sample.candidate(fmt.Sprintf("live-text-concurrency-%02d", index))
					input.CandidateIndex = index
					ctx, cancel := context.WithTimeout(context.Background(), harness.timeout)
					current := active.Add(1)
					for {
						previous := maximumActive.Load()
						if current <= previous || maximumActive.CompareAndSwap(previous, current) {
							break
						}
					}
					callStarted := time.Now()
					result, err := harness.client.Score(ctx, input)
					elapsed := time.Since(callStarted)
					active.Add(-1)
					cancel()
					outcomes <- outcome{index: index, result: result, input: input, elapsed: elapsed, err: err}
				}
			}()
		}
		for index := 0; index < totalCalls; index++ {
			jobs <- index
		}
		close(jobs)
		workers.Wait()
		close(outcomes)
		totalElapsed := time.Since(started)

		successes := 0
		var totalDuration time.Duration
		var longest time.Duration
		for outcome := range outcomes {
			if outcome.err != nil {
				t.Errorf("call=%d 真实并发请求或严格 JSON/schema 校验失败: %v", outcome.index, outcome.err)
				continue
			}
			if err := liveTextCheckProtocol(outcome.result, outcome.input); err != nil {
				t.Errorf("call=%d 真实并发响应协议无效: %v", outcome.index, err)
				continue
			}
			successes++
			totalDuration += outcome.elapsed
			if outcome.elapsed > longest {
				longest = outcome.elapsed
			}
		}
		if got := maximumActive.Load(); got > int32(harness.concurrency) {
			t.Fatalf("客户端并发越过上限: got=%d max=%d", got, harness.concurrency)
		}
		if successes != totalCalls {
			t.Fatalf("真实并发严格响应成功数=%d，期望=%d", successes, totalCalls)
		}
		average := totalDuration / time.Duration(successes)
		t.Logf("真实并发测量（非低配置性能承诺）: calls=%d worker_limit=%d observed_client_max=%d wall_elapsed=%s average_request=%s longest_request=%s",
			totalCalls, harness.concurrency, maximumActive.Load(), totalElapsed, average, longest)
	})
}
