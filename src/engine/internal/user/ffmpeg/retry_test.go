package ffmpeg

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRunWithMinRetry(t *testing.T) {
	t.Run("首次失败后成功且重试为最低并发", func(t *testing.T) {
		calls := 0
		retries := 0
		var retryArgs []string
		err := RunWithMinRetry(context.Background(), func(actx context.Context) error {
			calls++
			if calls > 1 {
				retryArgs = append(retryArgs, strings.Join(ThreadArgs(actx, []string{"-i", "x"}), " "))
			}
			if calls == 1 {
				return errors.New("首次失败")
			}
			return nil
		}, func(int, error) { retries++ })
		if err != nil || calls != 2 || retries != 1 {
			t.Fatalf("err=%v calls=%d retries=%d", err, calls, retries)
		}
		if len(retryArgs) != 1 {
			t.Fatalf("重试应恰好一次: %v", retryArgs)
		}
		for _, want := range []string{"-threads 1", "-filter_threads 1", "-filter_complex_threads 1"} {
			if !strings.Contains(retryArgs[0], want) {
				t.Fatalf("重试应最低并发,缺 %s: %s", want, retryArgs[0])
			}
		}
	})

	t.Run("三次失败后放弃", func(t *testing.T) {
		calls := 0
		retries := 0
		err := RunWithMinRetry(context.Background(), func(ctx context.Context) error {
			calls++
			return errors.New("生成失败")
		}, func(int, error) { retries++ })
		if err == nil || calls != 3 || retries != 2 {
			t.Fatalf("err=%v calls=%d retries=%d", err, calls, retries)
		}
	})

	t.Run("取消后不重试", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		retries := 0
		err := RunWithMinRetry(ctx, func(ctx context.Context) error {
			calls++
			cancel()
			return context.Canceled
		}, func(int, error) { retries++ })
		if !errors.Is(err, context.Canceled) || calls != 1 || retries != 0 {
			t.Fatalf("err=%v calls=%d retries=%d", err, calls, retries)
		}
	})

	t.Run("每次尝试带次数标记", func(t *testing.T) {
		var attempts []int
		err := RunWithMinRetry(context.Background(), func(actx context.Context) error {
			attempts = append(attempts, EncodeAttempt(actx))
			return errors.New("生成失败")
		}, nil)
		if err == nil || len(attempts) != 3 {
			t.Fatalf("err=%v attempts=%v", err, attempts)
		}
		for i, want := range []int{1, 2, 3} {
			if attempts[i] != want {
				t.Fatalf("attempts=%v, 第 %d 次应为 %d", attempts, i+1, want)
			}
		}
	})
}
