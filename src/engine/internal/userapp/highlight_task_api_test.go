package userapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlightapi"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/store"
)

func newHighlightTaskTestServer(t *testing.T) *server {
	t.Helper()
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("任务库未初始化")
	}
	t.Cleanup(func() { s.taskDB.Close() })
	return s
}

func TestHighlightTaskCreateValidationAndSnapshot(t *testing.T) {
	s, policy, _ := centerCreateFixture(t)

	src := filepath.Join(s.exeDir, "episodes")
	post := func(body string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/api/tasks", strings.NewReader(body))
		s.routes().ServeHTTP(recorder, request)
		return recorder
	}
	for _, body := range []string{
		`{"task_mode":"HIGHLIGHT","src_dir":"x","episode_regex":"^(\\d+)$","target":1}`,
		`{"task_mode":"highlight","master_file":"x","src_dir":"x","episode_regex":"^(\\d+)$","target":1}`,
		`{"task_mode":"highlight","src_dir":"x","episode_regex":"^(\\d+)$","target":0}`,
		`{"task_mode":"highlight","src_dir":"x","episode_regex":"^(\\d+)$","target":10000}`,
		`{"task_mode":"highlight","src_dir":"","target":1}`,
	} {
		if response := post(body); response.Code != 422 {
			t.Fatalf("非法高光请求应 422: %s => %d %s", body, response.Code, response.Body.String())
		}
	}
	if tasks, _ := s.taskDB.ListTasks(0); len(tasks) != 0 {
		t.Fatalf("门禁失败仍写数据库: %+v", tasks)
	}

	ref, _ := json.Marshal(policy.PolicyRef)
	response := post(`{"task_mode":"highlight","name":"高光项目","src_dir":` + jsonq(src) + `,"episode_files":["第1集.mp4"],"target":4,"model_execution":"center","export_policy_ref":` + string(ref) + `}`)
	if response.Code != 201 {
		t.Fatalf("高光创建失败: %d %s", response.Code, response.Body.String())
	}
	var created struct {
		Task store.Task `json:"task"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	tk := created.Task
	if tk.Mode != store.TaskModeHighlight || tk.Target != 4 || tk.MasterFile != "" || tk.PlannedTotal != nil {
		t.Fatalf("高光任务记录: %+v", tk)
	}
	mode, err := config.SnapshotTaskMode([]byte(tk.ParamsJSON))
	if err != nil || mode != store.TaskModeHighlight || !strings.Contains(tk.ParamsJSON, `"task_target":4`) || !strings.Contains(tk.ParamsJSON, `"highlight_center_execution"`) {
		t.Fatalf("高光快照未固化模式/目标/中心执行域: %s (%v)", tk.ParamsJSON, err)
	}
	var snapshotObject map[string]json.RawMessage
	if err := json.Unmarshal([]byte(tk.ParamsJSON), &snapshotObject); err != nil {
		t.Fatal(err)
	}
	highlightRaw, has := snapshotObject["highlight"]
	if !has {
		t.Fatalf("中心任务未持久化本地高光投影块: %s", tk.ParamsJSON)
	}
	var highlightBlock map[string]json.RawMessage
	if err := json.Unmarshal(highlightRaw, &highlightBlock); err != nil {
		t.Fatal(err)
	}
	if _, hasModel := highlightBlock["model"]; hasModel {
		t.Fatalf("本机执行档路径进入任务快照: %s", highlightRaw)
	}
	for _, forbidden := range []string{"SecretARN", "SecretVersionID", "api_key", `"scoring"`, "whisper_cli_path", "whisper_model_path", "vad_model_path"} {
		if strings.Contains(tk.ParamsJSON, forbidden) {
			t.Fatalf("创建时提前写入服务器域 %s: %s", forbidden, tk.ParamsJSON)
		}
	}
	stored, err := s.taskDB.GetTask(tk.ID)
	if err != nil || stored.Mode != store.TaskModeHighlight || stored.ParamsJSON != tk.ParamsJSON {
		t.Fatalf("详情模式投影: %+v err=%v", stored, err)
	}
}

func TestHighlightTaskCreateDirectoryOnlyScansSupportedVideos(t *testing.T) {
	s, policy, _ := centerCreateFixture(t)

	src := filepath.Join(s.exeDir, "directory-only")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"第1集.mp4", "第2集.mkv"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte("video"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ref, _ := json.Marshal(policy.PolicyRef)
	body := `{"task_mode":"highlight","name":"目录高光","src_dir":` + jsonq(src) + `,"target":2,"model_execution":"center","export_policy_ref":` + string(ref) + `}`
	response := httptest.NewRecorder()
	s.routes().ServeHTTP(response, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(body)))
	if response.Code != 201 {
		t.Fatalf("目录-only 高光创建失败: %d %s", response.Code, response.Body.String())
	}
	var created struct {
		Task store.Task `json:"task"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Task.EpisodeRegex != "" {
		t.Fatalf("目录-only 不应继承普通切片正则: %q", created.Task.EpisodeRegex)
	}
	episodes, err := userHighlightEpisodes(&created.Task)
	if err != nil {
		t.Fatal(err)
	}
	if got := highlightTestEpisodeNumbers(episodes); !reflect.DeepEqual(got, []int{1, 2}) {
		t.Fatalf("目录-only 默认扫描剧集 = %v, want [1 2]", got)
	}
}

func TestStandardTaskLegacyRequestAndTaskInfoUnchanged(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	body := `{"name":"普通","src_dir":"episodes","episode_regex":"^(\\d+)$","target":3}`
	response := httptest.NewRecorder()
	s.routes().ServeHTTP(response, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(body)))
	if response.Code != 201 {
		t.Fatalf("旧请求创建失败: %d %s", response.Code, response.Body.String())
	}
	var created struct {
		Task store.Task `json:"task"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatalf("创建响应解码失败: %v", err)
	}
	if created.Task.Mode != store.TaskModeStandard || strings.Contains(created.Task.ParamsJSON, "task_mode") {
		t.Fatalf("旧请求语义变化: %+v", created.Task)
	}
	info := map[string]any{"band": true, "target": 3, "hw": map[string]any{"os": "windows"}}
	before := map[string]any{"band": true, "target": 3, "hw": map[string]any{"os": "windows"}}
	if got := taskInfoWithMode(info, store.TaskModeStandard); !reflect.DeepEqual(got, before) {
		t.Fatalf("普通 task_info 变化: %#v", got)
	}
	highlightInfo := taskInfoWithMode(info, store.TaskModeHighlight)
	if highlightInfo["task_mode"] != store.TaskModeHighlight || len(highlightInfo) != 4 {
		t.Fatalf("高光 task_info 缺少可选模式: %#v", highlightInfo)
	}
}

func TestTaskModeRestoreUsesSnapshotNotGlobalConfig(t *testing.T) {
	local := config.DefaultLocal()
	local.Highlight.Local.SceneThreshold = 0.9
	standardParams, _ := config.MarshalTaskSnapshot(local, store.TaskModeStandard, 2)
	standard := &store.Task{ID: 1, Mode: store.TaskModeStandard, ParamsJSON: string(standardParams)}
	if mode, err := taskModeFromTask(standard); err != nil || mode != store.TaskModeStandard {
		t.Fatalf("普通任务被全局高光配置污染: %s %v", mode, err)
	}
	highlightParams, err := config.MarshalTaskSnapshot(local, store.TaskModeHighlight, 2)
	if err != nil {
		t.Fatal(err)
	}
	public := engineHighlightConfig()
	public.Version = 1
	frozenParams, err := config.WithCenterSnapshotHighlightExecution(string(highlightParams), public)
	if err != nil {
		t.Fatal(err)
	}
	highlight := &store.Task{ID: 2, Mode: store.TaskModeHighlight, ParamsJSON: frozenParams}
	if mode, err := taskModeFromTask(highlight); err != nil || mode != store.TaskModeHighlight {
		t.Fatalf("高光快照恢复失败: %s %v", mode, err)
	}
	s := &server{}
	if err := s.startTaskRun(highlight); !errors.Is(err, errFFmpegNotReady) {
		t.Fatalf("高光应进入自身执行链并先通过 ffmpeg 就绪门禁: %v", err)
	}
	mismatch := &store.Task{ID: 3, Mode: store.TaskModeStandard, ParamsJSON: frozenParams}
	if _, err := taskModeFromTask(mismatch); err == nil {
		t.Fatal("列与快照模式不一致必须拒绝")
	}
}

func TestUserHighlightEpisodesHonorsTaskInputMode(t *testing.T) {
	folder := t.TempDir()
	selectedPaths := []string{
		filepath.Join(folder, "目标剧-第1集.mp4"),
		filepath.Join(folder, "目标剧-第3集.mp4"),
	}
	extraPath := filepath.Join(folder, "额外剧-第2集.mp4")
	for _, path := range append(append([]string(nil), selectedPaths...), extraPath) {
		if err := os.WriteFile(path, []byte("test video"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("自动识别排除同目录额外剧集", func(t *testing.T) {
		episodes, err := userHighlightEpisodes(&store.Task{
			SrcDir: folder, EpisodeRegex: `^目标剧-第(\d+)集\.mp4$`,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := highlightTestEpisodeNumbers(episodes); !reflect.DeepEqual(got, []int{1, 3}) {
			t.Fatalf("进入分析/评分的剧集 = %v，额外剧集不应入选", got)
		}
		for _, episode := range episodes {
			if episode.VideoPath == extraPath {
				t.Fatalf("额外剧集进入分析/评分: %s", episode.VideoPath)
			}
		}
	})

	t.Run("显式文件优先于继承的正则配置", func(t *testing.T) {
		files, _ := json.Marshal([]string{extraPath})
		episodes, err := userHighlightEpisodes(&store.Task{
			SrcDir: folder, EpisodeRegex: `^目标剧-第(\d+)集\.mp4$`, EpisodeFiles: string(files),
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := highlightTestEpisodeNumbers(episodes); !reflect.DeepEqual(got, []int{2}) {
			t.Fatalf("显式文件输入 = %v，want [2]", got)
		}
	})

	t.Run("旧任务空正则保留全目录扫描", func(t *testing.T) {
		episodes, err := userHighlightEpisodes(&store.Task{SrcDir: folder})
		if err != nil {
			t.Fatal(err)
		}
		if got := highlightTestEpisodeNumbers(episodes); !reflect.DeepEqual(got, []int{1, 2, 3}) {
			t.Fatalf("旧任务剧集 = %v，want [1 2 3]", got)
		}
	})
}

func highlightTestEpisodeNumbers(episodes []domain.Episode) []int {
	numbers := make([]int, 0, len(episodes))
	for _, episode := range episodes {
		numbers = append(numbers, episode.EpisodeNumber)
	}
	return numbers
}

func TestHighlightErrorMessageUsesStableChineseDiagnostics(t *testing.T) {
	cases := []struct {
		code highlightapi.ErrorCode
		want string
	}{
		{highlightapi.CodeInvalidRequest, "高光请求无效"},
		{highlightapi.CodeUnauthorized, "授权失败"},
		{highlightapi.CodeForbidden, "无权使用"},
		{highlightapi.CodeQuotaExceeded, "配额不足或已用尽"},
		{highlightapi.CodeConfigInvalid, "配置无效"},
		{highlightapi.CodeConfigNotFound, "未找到高光配置"},
		{highlightapi.CodeConfigChanged, "配置已变更"},
		{highlightapi.CodeProviderTimeout, "响应超时"},
		{highlightapi.CodeProviderUnavailable, "暂时不可用"},
		{highlightapi.CodeProviderResponse, "无效响应"},
		{highlightapi.CodeProviderFailure, "处理失败"},
		{highlightapi.CodeRateLimited, "请求过于频繁"},
		{highlightapi.CodeTemporarilyUnavailable, "授权服务暂时不可用"},
		{highlightapi.CodeInternal, "内部错误"},
	}
	const sensitiveMessage = "sk-private-key SecretARN=private-arn 提示词与台词 data:image/jpeg;base64,cHJpdmF0ZQ== 模型原始响应"
	for _, testCase := range cases {
		t.Run(string(testCase.code), func(t *testing.T) {
			err := fmt.Errorf("任务失败: %w", &highlightapi.Error{Code: testCase.code, Message: sensitiveMessage})
			got := highlightErrorMessage(err)
			if !strings.Contains(got, testCase.want) || !strings.Contains(got, string(testCase.code)) {
				t.Fatalf("中文诊断 = %q，应包含 %q 和稳定码 %s", got, testCase.want, testCase.code)
			}
			if strings.Contains(got, sensitiveMessage) || strings.Contains(got, "sk-private-key") ||
				strings.Contains(got, "private-arn") || strings.Contains(got, "提示词") ||
				strings.Contains(got, "台词") || strings.Contains(got, "base64") || strings.Contains(got, "原始响应") {
				t.Fatalf("已知错误泄露了远端敏感内容: %q", got)
			}
		})
	}
}

func TestTaskRunErrorMessagePreservesUnknownAndStandardErrors(t *testing.T) {
	unknown := &highlightapi.Error{Code: "HIGHLIGHT_FUTURE_CODE", Message: "safe future diagnostic"}
	if got, want := highlightErrorMessage(unknown), "safe future diagnostic (HIGHLIGHT_FUTURE_CODE)"; got != want {
		t.Fatalf("未知高光错误 = %q，want %q", got, want)
	}
	wrappedUnknown := fmt.Errorf("安全上下文: %w", unknown)
	if got := highlightErrorMessage(wrappedUnknown); got != wrappedUnknown.Error() {
		t.Fatalf("包装后的未知高光错误未保留原文: %q", got)
	}
	plain := errors.New("既有高光错误原文")
	if got := taskRunErrorMessage(store.TaskModeHighlight, plain); got != plain.Error() {
		t.Fatalf("普通高光错误被改写: %q", got)
	}
	standard := &highlightapi.Error{Code: highlightapi.CodeQuotaExceeded, Message: "legacy English diagnostic"}
	if got := taskRunErrorMessage(store.TaskModeStandard, standard); got != standard.Error() {
		t.Fatalf("普通切片/V3 错误文案变化: %q", got)
	}
	localized := taskRunErrorMessage(store.TaskModeHighlight, standard)
	if !strings.Contains(localized, "配额不足或已用尽") || strings.Contains(localized, standard.Message) {
		t.Fatalf("高光任务边界未使用中文诊断: %q", localized)
	}
}

// 管理版经 resolve 下发的开关必须落进执行分析配置;用户版未手动开启时,
// 本地默认关闭覆盖服务器 true,避免初始状态静默直裁。
func TestPublicHighlightAnalysisCarriesScoringSelectionDisabled(t *testing.T) {
	public := highlightapi.DefaultStreamPublicConfig()
	public.Quality.ScoringSelectionDisabled = true
	analysis := publicHighlightAnalysis(public)
	if !analysis.Quality.ScoringSelectionDisabled {
		t.Fatalf("resolve 开关未进入执行分析配置: %+v", analysis)
	}
	s := newHighlightTaskTestServer(t)
	resolved := engineHighlightConfig()
	resolved.HighlightAnalysisCfg = analysis
	if overlaid := s.applyLocalHighlightOverlay(resolved); overlaid.Quality.ScoringSelectionDisabled {
		t.Fatalf("服务器开启值越过了本地默认关闭: %+v", overlaid.HighlightAnalysisCfg)
	}
	off := publicHighlightAnalysis(highlightapi.DefaultStreamPublicConfig())
	if off.Quality.ScoringSelectionDisabled {
		t.Fatal("关闭态被误读为开启")
	}
}

// 每集保底 0(不保底)是合法值:显式 0 必须穿过 PUT 覆盖层、config.json、GET 回显、
// 任务快照与执行域固化。任何一跳把 0 当"未设置"都会静默恢复成保底 1。
func TestHighlightZeroEpisodeMinimumSurvivesEveryProjection(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	put := httptest.NewRecorder()
	s.routes().ServeHTTP(put, httptest.NewRequest("PUT", "/api/config",
		strings.NewReader(`{"highlight":{"quality":{"min_highlights_per_episode":0}}}`)))
	if put.Code != 200 {
		t.Fatalf("PUT 保底 0 失败: %d %s", put.Code, put.Body.String())
	}
	disk, err := os.ReadFile(s.cfgPath)
	if err != nil || !strings.Contains(string(disk), `"min_highlights_per_episode":0`) {
		t.Fatalf("config.json 未落盘显式 0: %s err=%v", disk, err)
	}
	get := httptest.NewRecorder()
	s.routes().ServeHTTP(get, httptest.NewRequest("GET", "/api/config", nil))
	var projection struct {
		Highlight struct {
			Quality map[string]json.RawMessage `json:"quality"`
		} `json:"highlight"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &projection); err != nil {
		t.Fatal(err)
	}
	if raw, present := projection.Highlight.Quality["min_highlights_per_episode"]; !present || string(raw) != "0" {
		t.Fatalf("GET 投影未回显显式 0: %s", get.Body.String())
	}
	loaded, err := s.loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.HighlightOverride.Quality.MinHighlightsPerEpisode == nil || *loaded.HighlightOverride.Quality.MinHighlightsPerEpisode != 0 {
		t.Fatalf("覆盖层把 0 当成未设置: %+v", loaded.HighlightOverride)
	}
	public := engineHighlightConfig()
	public.Version = 1
	public.Quality.MinHighlightsPerEpisode = 3
	overlaid := s.applyLocalHighlightOverlay(public)
	if overlaid.Quality.MinHighlightsPerEpisode != 0 {
		t.Fatalf("本地覆盖 0 未胜过服务器底值: %+v", overlaid.HighlightAnalysisCfg)
	}
	params, err := config.MarshalTaskSnapshot(loaded, store.TaskModeHighlight, 1)
	if err != nil {
		t.Fatal(err)
	}
	frozenJSON, err := config.WithCenterSnapshotHighlightExecution(string(params), overlaid)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := config.HighlightExecutionFromTask(frozenJSON)
	if err != nil || frozen == nil {
		t.Fatalf("执行域固化失败: %v", err)
	}
	if frozen.Analysis.Quality.MinHighlightsPerEpisode != 0 {
		t.Fatalf("执行快照把保底 0 恢复成 %d", frozen.Analysis.Quality.MinHighlightsPerEpisode)
	}
}
