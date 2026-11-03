package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"fengshen-slicer/generation_server/testsupport"
)

type adminResponse struct {
	OK           bool   `json:"ok"`
	Code         string `json:"code"`
	Message      string `json:"message"`
	ParamVersion int64  `json:"param_version"`
}

func seedBilling(ctx context.Context, baseURL, rootPassword string, upstreams *testsupport.Upstreams) error {
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: noRedirect}
	login, err := adminRequest(ctx, client, baseURL, "", http.MethodPost, "/admin/login", map[string]any{
		"username": "root", "password": rootPassword,
	})
	if err != nil {
		return err
	}
	var session struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(login.Message), &session); err != nil || session.Token == "" {
		return fmt.Errorf("root 登录响应无效")
	}
	current, err := adminRequest(ctx, client, baseURL, session.Token, http.MethodGet, "/admin/params?track=v3", nil)
	if err != nil && current.Code != "NO_PARAMS" {
		return err
	}
	if current.ParamVersion == 0 {
		payload := map[string]any{
			"contract_version": 2,
			"server": map[string]any{
				"templates": []any{map[string]any{
					"id": "portrait-template", "version": 7, "name": "正脸模板",
					"visual_requirement": "原始画面需求", "camera_requirement": "原始运镜需求", "dialogue_text": "原始人物台词",
				}},
				"poll_interval_seconds": 1,
			},
		}
		if _, err := adminRequest(ctx, client, baseURL, session.Token, http.MethodPut, "/admin/params?track=v3", map[string]any{
			"payload": payload, "base_version": 0,
		}); err != nil {
			return err
		}
	}
	system := map[string]any{"server": map[string]any{
		"deepseek": map[string]any{"url": upstreams.DeepSeekURL(), "model": "deepseek-v4.1-flash"},
		"minimax":  map[string]any{"url": upstreams.MiniMaxURL(), "model": "MiniMax-H3"},
	}}
	if _, err := adminRequest(ctx, client, baseURL, session.Token, http.MethodPut, "/admin/params/system?track=v3", map[string]any{
		"payload": system,
	}); err != nil {
		return err
	}
	for _, provider := range []struct {
		name string
		key  string
	}{{"deepseek", sandboxDeepSeekKey}, {"minimax", sandboxMiniMaxKey}} {
		if _, err := adminRequest(ctx, client, baseURL, session.Token, http.MethodPut, "/admin/params/provider-key?track=v3", map[string]any{
			"provider": provider.name, "key": provider.key,
		}); err != nil {
			return err
		}
	}
	return nil
}

func adminRequest(ctx context.Context, client *http.Client, baseURL, token, method, path string, body any) (adminResponse, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return adminResponse{}, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, baseURL+path, reader)
	if err != nil {
		return adminResponse{}, err
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		return adminResponse{}, err
	}
	defer response.Body.Close()
	var result adminResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&result); err != nil {
		return adminResponse{}, fmt.Errorf("billing 返回无效响应(HTTP %d)", response.StatusCode)
	}
	if !result.OK {
		return result, fmt.Errorf("billing %s %s 失败: %s", method, path, result.Code)
	}
	return result, nil
}
