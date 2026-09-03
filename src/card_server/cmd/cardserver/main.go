// cardserver Lambda 入口:API Gateway REST API(HTTPS JSON 信封,payload v1)。
// 中国区(北京/宁夏)API Gateway 只支持 REST API、且无 Lambda Function URL,
// 故走 REST API;事件为 APIGatewayProxyRequest(v1),非 HTTP API 的 v2。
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
	lambda.Start(handle)
}

func handle(ctx context.Context, ev events.APIGatewayProxyRequest) (events.APIGatewayProxyResponse, error) {
	body := ev.Body
	if ev.IsBase64Encoded {
		b, err := base64.StdEncoding.DecodeString(body)
		if err != nil {
			return reply(http.StatusBadRequest, core.Resp{OK: false, Code: core.CodeBadRequest, Message: "body base64 非法"}), nil
		}
		body = string(b)
	}
	resp := srv.HandleRequest(ctx, core.Request{
		Method:     ev.HTTPMethod,
		Path:       requestPath(ev),
		Body:       []byte(body),
		SourceIP:   ev.RequestContext.Identity.SourceIP,
		AuthHeader: header(ev.Headers, "authorization"),
	}, project.GetStrategy)
	status := http.StatusOK
	if !resp.OK {
		status = statusOf(resp.Code)
	}
	return reply(status, resp), nil
}

// requestPath 从 REST API /{proxy+} 事件还原业务路径。
// payload v1 的 ev.Path 带阶段前缀(如 /Prod/admin/projects),会破坏 core 的 "/admin/" 前缀路由;
// 改用 PathParameters["proxy"](不含阶段)重建 "/admin/...",并把查询串拼回(core.parseQuery 从 Path 里拆 query)。
func requestPath(ev events.APIGatewayProxyRequest) string {
	p := "/"
	if proxy, ok := ev.PathParameters["proxy"]; ok && proxy != "" {
		p = "/" + proxy
	} else if ev.Path != "" {
		p = ev.Path
	}
	if q := rawQuery(ev); q != "" {
		p += "?" + q
	}
	return p
}

// rawQuery 把 REST API 解析好的查询参数拼回 k=v&k=v(core.parseQuery 不做 URL 解码,值按原样传)。
func rawQuery(ev events.APIGatewayProxyRequest) string {
	var sb strings.Builder
	first := true
	if len(ev.MultiValueQueryStringParameters) > 0 {
		for k, vs := range ev.MultiValueQueryStringParameters {
			for _, v := range vs {
				if !first {
					sb.WriteByte('&')
				}
				first = false
				sb.WriteString(k)
				sb.WriteByte('=')
				sb.WriteString(v)
			}
		}
		return sb.String()
	}
	for k, v := range ev.QueryStringParameters {
		if !first {
			sb.WriteByte('&')
		}
		first = false
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(v)
	}
	return sb.String()
}

// header 大小写不敏感取请求头(REST API v1 头键大小写不固定)。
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

func reply(status int, r core.Resp) events.APIGatewayProxyResponse {
	b, _ := json.Marshal(r)
	return events.APIGatewayProxyResponse{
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
