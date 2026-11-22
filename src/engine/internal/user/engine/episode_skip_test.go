package engine

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/scan"
)

func testEpisodeNumbers(episodes []scan.Episode) []int {
	numbers := make([]int, 0, len(episodes))
	for _, episode := range episodes {
		numbers = append(numbers, episode.Num)
	}
	return numbers
}

func TestRunMasterWithEpisodeSkipReplansWithLaterEpisodes(t *testing.T) {
	for _, stage := range []string{"overlap", "master"} {
		t.Run(stage, func(t *testing.T) {
			episodes := []scan.Episode{{Num: 1}, {Num: 2}, {Num: 3}}
			durations := map[int]float64{1: 10, 2: 10, 3: 10}
			detected := [][]int{}
			built := [][]int{}
			failed := false
			detect := func(plan []scan.Episode) (map[string]float64, error) {
				detected = append(detected, testEpisodeNumbers(plan))
				if stage == "overlap" && !failed {
					failed = true
					return nil, &scan.EpisodeFailure{Num: 2, Stage: "重叠检测", Err: errors.New("损坏帧")}
				}
				return map[string]float64{}, nil
			}
			build := func(plan []scan.Episode, _ map[string]float64) (string, error) {
				built = append(built, testEpisodeNumbers(plan))
				if stage == "master" && !failed {
					failed = true
					return "", &scan.EpisodeFailure{Num: 2, Stage: "分段转码", Err: errors.New("转码失败")}
				}
				return "master.mp4", nil
			}
			events := make(chan Event, 16)
			path, err := runMasterWithEpisodeSkip(context.Background(), episodes, durations, 15, events, detect, build)
			if err != nil || path != "master.mp4" {
				t.Fatalf("skip replan failed: path=%q err=%v", path, err)
			}
			wantDetected := [][]int{{1, 2}, {1, 3}}
			if !reflect.DeepEqual(detected, wantDetected) {
				t.Fatalf("overlap was not rerun for the new adjacency: got=%v want=%v", detected, wantDetected)
			}
			if len(built) == 0 || !reflect.DeepEqual(built[len(built)-1], []int{1, 3}) {
				t.Fatalf("later episode was not added after skipping episode 2: %v", built)
			}
			close(events)
			warning := false
			for event := range events {
				if event.Level == LevelWarn && strings.Contains(event.Msg, "第2集") && strings.Contains(event.Msg, "已跳过该集") {
					warning = true
				}
			}
			if !warning {
				t.Fatal("episode skip was not reported in task logs")
			}
		})
	}
}

func TestRunMasterWithEpisodeSkipPreservesGlobalFailures(t *testing.T) {
	episodes := []scan.Episode{{Num: 1}, {Num: 2}}
	durations := map[int]float64{1: 10, 2: 10}
	globalErr := errors.New("catalog/output persistence failed")
	called := 0
	_, err := runMasterWithEpisodeSkip(context.Background(), episodes, durations, 0, make(chan Event, 8),
		func([]scan.Episode) (map[string]float64, error) {
			called++
			return nil, globalErr
		},
		func([]scan.Episode, map[string]float64) (string, error) {
			t.Fatal("master build must not run after a global detection failure")
			return "", nil
		})
	if !errors.Is(err, globalErr) || called != 1 {
		t.Fatalf("global error was swallowed or retried: calls=%d err=%v", called, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called = 0
	_, err = runMasterWithEpisodeSkip(ctx, episodes, durations, 0, make(chan Event, 1),
		func([]scan.Episode) (map[string]float64, error) {
			called++
			return nil, nil
		},
		func([]scan.Episode, map[string]float64) (string, error) { return "", nil })
	if !errors.Is(err, context.Canceled) || called != 0 {
		t.Fatalf("cancellation was converted into episode processing: calls=%d err=%v", called, err)
	}
}

func TestRunMasterWithEpisodeSkipFailsWhenEveryEpisodeFails(t *testing.T) {
	episodes := []scan.Episode{{Num: 1}, {Num: 2}, {Num: 3}}
	durations := map[int]float64{1: 10, 2: 10, 3: 10}
	calls := 0
	_, err := runMasterWithEpisodeSkip(context.Background(), episodes, durations, 0, make(chan Event, 16),
		func(plan []scan.Episode) (map[string]float64, error) {
			calls++
			return nil, &scan.EpisodeFailure{Num: plan[0].Num, Stage: "重叠检测", Err: errors.New("bad episode")}
		},
		func([]scan.Episode, map[string]float64) (string, error) {
			t.Fatal("master build must not run when every detection fails")
			return "", nil
		})
	if err == nil || !strings.Contains(err.Error(), "所有剧集均处理失败") || calls != len(episodes) {
		t.Fatalf("all-failed task did not fail cleanly: calls=%d err=%v", calls, err)
	}
}
