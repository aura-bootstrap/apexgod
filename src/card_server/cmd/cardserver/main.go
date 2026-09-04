// cardserver Lambda 入口:Lambda Function URL(公网 HTTPS JSON 信封,payload v2)。
// 全球账号(ap-east-1 香港)仅用 Lambda + DynamoDB,Function URL 直接暴露,无 API Gateway、无阶段前缀。
// 事件为 LambdaFunctionURLRequest(v2):路径取 RawPath,查询取 RawQueryString。
// 构建:GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bootstrap ./cmd/cardserver
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"

	"fengshen-slicer/cardserver/internal/core"
	"fengshen-slicer/cardserver/internal/project"
)

var srv *core.Server

func main() {
	var err error
	srv, err = core.NewServerFromEnv(context.Background())
	if err != nil {
		log.Fatalf("cardserver init: %v", err)
	}
	srv.Projects = project.ListProjects
	// 冷启动幂等种入 root(读 ADMIN_ROOT_PASSWORD);best-effort,失败仅日志不致命。
	if err := srv.EnsureRoot(context.Background()); err != nil {
		log.Printf("cardserver: 种入 root 跳过/失败: %v", err)
	}
	lambda.Start(handle)
}

func handle(ctx context.Context, ev events.LambdaFunctionURLRequest) (events.LambdaFunctionURLResponse, error) {
	body := ev.Body
	if ev.IsBase64Encoded {
		b, err := base64.StdEncoding.DecodeString(body)
		if err != nil {
			return reply(http.StatusBadRequest, core.Resp{OK: false, Code: core.CodeBadRequest, Message: "body base64 非法"}), nil
		}
		body = string(b)
	}
	resp := srv.HandleRequest(ctx, core.Request{
		Method:     ev.RequestContext.HTTP.Method,
		Path:       requestPath(ev),
		Body:       []byte(body),
		SourceIP:   ev.RequestContext.HTTP.SourceIP,
		AuthHeader: header(ev.Headers, "authorization"),
	}, project.GetStrategy)
	status := http.StatusOK
	if !resp.OK {
		status = statusOf(resp.Code)
	}
	return reply(status, resp), nil
}

// requestPath 取 Function URL 的业务路径:RawPath 不含阶段前缀(Function URL 无阶段),
// 原样交给 core("/admin/*" 走管理,"/" 走客户端信封);再把 RawQueryString 拼回。
// core.parseQuery 从 Path 里拆 query、不做 URL 解码;本 API 的查询值(project/batch/card_key)均 URL 安全。
func requestPath(ev events.LambdaFunctionURLRequest) string {
	p := ev.RawPath
	if p == "" {
		p = "/"
	}
	if ev.RawQueryString != "" {
		p += "?" + ev.RawQueryString
	}
	return p
}

// header 大小写不敏感取请求头(Function URL v2 头键已被 Lambda 归一为小写,这里仍保险遍历)。
func header(h map[string]string, name string) string {
	if v, ok := h[name]; ok {
		return v
	}
	for k, v := range h {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func reply(status int, r core.Resp) events.LambdaFunctionURLResponse {
	b, _ := json.Marshal(r)
	return events.LambdaFunctionURLResponse{
		StatusCode: status,
		Headers:    map[string]string{"content-type": "application/json; charset=utf-8"},
		Body:       string(b),
	}
}

// statusOf 错误码 → HTTP 状态(业务 200 外按语义分)。
func statusOf(code string) int {
	switch code {
	case core.CodeUnauthorized:
		return http.StatusUnauthorized
	case core.CodeForbidden:
		return http.StatusForbidden
	case core.CodeConflict:
		return http.StatusConflict
	case core.CodeRateLimited:
		return http.StatusTooManyRequests
	case core.CodeServerBusy:
		return http.StatusServiceUnavailable
	case core.CodeBadRequest, core.CodeTaskInfoInvalid, core.CodeProjectUnknown, core.CodeReplay, core.CodeTSSkew:
		return http.StatusBadRequest
	default:
		return http.StatusForbidden // CARD_* 授权拒绝
	}
}
