//go:build live

package scoring_test

import (
	"context"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/scoring"
)

func TestLiveOpenAICompatibleContract(t *testing.T) {
	configPath := os.Getenv("MYCLIP_LIVE_AI_CONFIG")
	if configPath == "" {
		t.Skip("显式设置 MYCLIP_LIVE_AI_CONFIG 后执行真实 AI 契约测试")
	}
	config, err := scoring.LoadConfig(configPath)
	if err != nil {
		t.Fatal("真实 AI 配置无效")
	}
	client, err := scoring.NewClient(config)
	if err != nil {
		t.Fatal("真实 AI 客户端初始化失败")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(config.TimeoutSec)*time.Second)
	defer cancel()
	request := scoring.ScoringRequest{
		EpisodeNumber: 1, StartSec: 0, EndSec: 30,
		Transcript:        "可选语句（ID、源视频秒数、原文）：\nU00001 [1.000-3.000s] 你好。",
		Context:           "带时间的前后文（仅供理解）：\nU00001 [1.000-3.000s] 你好。",
		AudioSummary:      "语音来源：live-contract；未测量音量、情绪或说话人。",
		ShotSummary:       "拼版是等间隔采样而非连续视频。",
		MinHighlightScore: 0.7, MinCompletenessScore: 0.8,
	}
	events, err := client.ScoreEvents(ctx, request)
	if err != nil {
		t.Fatal("真实文本请求未满足严格 JSON 协议")
	}
	for _, event := range events {
		if event == nil {
			t.Fatal("真实响应包含结构无效事件")
		}
	}
	if !config.VisionEnabled {
		t.Log("视觉已关闭，跳过真实图像请求")
		return
	}
	sheet := filepath.Join(t.TempDir(), "sheet.jpg")
	file, err := os.Create(sheet)
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(file, image.NewRGBA(image.Rect(0, 0, 6, 4)), &jpeg.Options{Quality: 80}); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	request.ContactSheetPath = sheet
	if _, err := client.ScoreEvents(ctx, request); err != nil {
		t.Fatal("真实视觉请求未满足图文协议")
	}
}
