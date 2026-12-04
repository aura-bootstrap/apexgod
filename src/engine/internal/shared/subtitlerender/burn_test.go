package subtitlerender

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeRunner struct {
	filters   string
	args      [][]string
	output    bool
	duration  float64
	outputErr error
	runHook   func([]string)
}

func (f *fakeRunner) Run(_ context.Context, args []string, stderrFile string) error {
	f.args = append(f.args, append([]string(nil), args...))
	if len(args) > 0 && args[len(args)-1] == "-filters" {
		return os.WriteFile(stderrFile, []byte(f.filters), 0o600)
	}
	if f.runHook != nil {
		f.runHook(args)
	}
	if !f.output {
		return errors.New("无烧录产物")
	}
	return os.WriteFile(args[len(args)-1], []byte("video"), 0o600)
}

func (f *fakeRunner) Output(_ context.Context, args []string) ([]byte, error) {
	f.args = append(f.args, append([]string(nil), args...))
	if f.outputErr != nil {
		return nil, f.outputErr
	}
	return []byte(f.filters), nil
}

func (f *fakeRunner) ProbeDuration(context.Context, string) (float64, error) {
	return f.duration, nil
}

func fakeBurnInputs(t *testing.T, dir string) (input, ass, fontsDir string) {
	t.Helper()
	input = filepath.Join(dir, "in.mp4")
	ass = filepath.Join(dir, "dialogue.ass")
	fontsDir = filepath.Join(dir, "source-fonts")
	if err := os.Mkdir(fontsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	assData := "[V4+ Styles]\nStyle: Subtitle,TestFont,32,0,0,0,0,0,0,0,0,100,100,0,0,1,2,1,2,48,48,36,1\n\n[Events]\nDialogue: 0,0:00:00.00,0:00:01.00,Subtitle,,0,0,0,,测试\n"
	for path, data := range map[string][]byte{
		input:                                    []byte("input"),
		ass:                                      []byte(assData),
		filepath.Join(fontsDir, "selected.otf"):  []byte("selected-font"),
		filepath.Join(fontsDir, "decoy.otf"):     []byte("decoy-font"),
		filepath.Join(fontsDir, "manifest.json"): []byte(`{"fonts":[{"file":"selected.otf","name":"TestFont"},{"file":"decoy.otf","name":"OtherFont"}]}`),
	} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return input, ass, fontsDir
}

func TestBurnUsesPrivateASSAndOnlySelectedFont(t *testing.T) {
	dir := t.TempDir()
	input, ass, fontsDir := fakeBurnInputs(t, dir)
	originalASS, err := os.ReadFile(ass)
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{filters: " ... ass               V->V       Render ASS subtitles", output: true, duration: 12.05}
	runner.runHook = func(args []string) {
		filter := ""
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-vf" {
				filter = args[i+1]
			}
		}
		if !strings.Contains(filter, ".subtitle-input.ass") || strings.Contains(filter, "dialogue.ass") || strings.Contains(filter, "source-fonts") {
			t.Errorf("libass 未使用私有 ASS/字体目录: %s", filter)
		}
		staged, err := filepath.Glob(filepath.Join(dir, ".subtitle-burn-*", ".subtitle-input.ass"))
		if err != nil || len(staged) != 1 {
			t.Errorf("私有 ASS 暂存文件 = %v, %v", staged, err)
			return
		}
		if data, err := os.ReadFile(staged[0]); err != nil || string(data) != string(originalASS) {
			t.Errorf("私有 ASS 内容不一致: %v", err)
		}
		fontDirs, err := filepath.Glob(filepath.Join(dir, ".subtitle-burn-*", "fonts-*"))
		if err != nil || len(fontDirs) != 1 {
			t.Errorf("私有字体目录 = %v, %v", fontDirs, err)
			return
		}
		entries, err := os.ReadDir(fontDirs[0])
		if err != nil || len(entries) != 1 || entries[0].Name() != "font.otf" {
			t.Errorf("fontsdir 未隔离为仅所选字体: %v, %v", entries, err)
			return
		}
		if data, err := os.ReadFile(filepath.Join(fontDirs[0], entries[0].Name())); err != nil || string(data) != "selected-font" {
			t.Errorf("所选字体内容错误: %q, %v", data, err)
		}
	}
	output := filepath.Join(dir, "out.mp4")
	if err := Burn(context.Background(), runner, input, ass, output, fontsDir, 17, 12, dir); err != nil {
		t.Fatal(err)
	}
	if len(runner.args) != 2 {
		t.Fatalf("调用次数=%d", len(runner.args))
	}
	args := strings.Join(runner.args[1], " ")
	for _, expected := range []string{"ass=filename=", "fontsdir=", "libx264", "-crf 17", "-c:a copy"} {
		if !strings.Contains(args, expected) {
			t.Fatalf("烧录参数缺少 %q: %s", expected, args)
		}
	}
	if data, err := os.ReadFile(output); err != nil || string(data) != "video" {
		t.Fatalf("产物未原子发布: %q %v", data, err)
	}
	if matches, err := filepath.Glob(filepath.Join(dir, ".subtitle-burn-*")); err != nil || len(matches) != 0 {
		t.Fatalf("私有烧录目录未清理: %v, %v", matches, err)
	}
}

func TestBurnRejectsMissingLibASSWithStableError(t *testing.T) {
	dir := t.TempDir()
	input, ass, fontsDir := fakeBurnInputs(t, dir)
	runner := &fakeRunner{filters: " ... subtitles        V->V       Render text subtitles", output: true, duration: 1}
	err := Burn(context.Background(), runner, input, ass, filepath.Join(dir, "out.mp4"), fontsDir, 17, 1, dir)
	if !errors.Is(err, ErrDependencyMissing) || !strings.Contains(err.Error(), "libass") {
		t.Fatalf("缺少 libass 错误 = %v", err)
	}
	if len(runner.args) != 1 {
		t.Fatal("能力检查失败后仍开始烧录")
	}
}

func TestEnsureLibASSFailureHasStableError(t *testing.T) {
	runner := &fakeRunner{outputErr: errors.New("binary missing")}
	if err := EnsureLibASS(context.Background(), runner, t.TempDir()); !errors.Is(err, ErrDependencyMissing) {
		t.Fatalf("能力探测错误 = %v", err)
	}
	if err := EnsureLibASS(context.Background(), nil, t.TempDir()); !errors.Is(err, ErrDependencyMissing) {
		t.Fatalf("空执行器错误 = %v", err)
	}
}

func TestBurnRejectsDurationDrift(t *testing.T) {
	dir := t.TempDir()
	input, ass, fontsDir := fakeBurnInputs(t, dir)
	runner := &fakeRunner{filters: " ... ass V->V render", output: true, duration: 2}
	err := Burn(context.Background(), runner, input, ass, filepath.Join(dir, "out.mp4"), fontsDir, 17, 1, dir)
	if err == nil || !strings.Contains(err.Error(), "时长") {
		t.Fatalf("时长漂移必须失败: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "out.mp4")); !os.IsNotExist(statErr) {
		t.Fatal("失败产物被发布")
	}
}

func TestASSFilterEscapesWindowsPath(t *testing.T) {
	filter := ASSFilter(`C:\work dir\a'b.ass`, `D:\fonts`)
	if !strings.Contains(filter, `C\:/work dir/a`) || strings.Contains(filter, "Dialogue:") {
		t.Fatalf("滤镜路径转义错误: %s", filter)
	}
	if strings.Count(filter, "fontsdir=") != 1 {
		t.Fatalf("fontsdir 缺失: %s", filter)
	}
}
