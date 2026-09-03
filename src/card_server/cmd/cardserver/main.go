// cardserver Lambda 入口:Function URL(HTTPS JSON 信封)。
// 构建:GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o bootstrap ./cmd/cardserver
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"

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

func handle(ctx context.Context, ev events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	body := ev.Body
	if ev.IsBase64Encoded {
		b, err := base64.StdEncoding.DecodeString(body)
		if err != nil {
			return reply(http.StatusBadRequest, core.Resp{OK: false, Code: core.CodeBadRequest, Message: "body base64 非法"}), nil
		}
		body = string(b)
	}
	path := ev.RawPath
	if ev.RawQueryString != "" {
		path += "?" + ev.RawQueryString
	}
	resp := srv.HandleRequest(ctx, core.Request{
		Method:     ev.RequestContext.HTTP.Method,
		Path:       path,
		Body:       []byte(body),
		SourceIP:   ev.RequestContext.HTTP.SourceIP,
		AuthHeader: ev.Headers["authorization"],
	}, project.GetStrategy)
	status := http.StatusOK
	if !resp.OK {
		status = statusOf(resp.Code)
	}
	return reply(status, resp), nil
}

func reply(status int, r core.Resp) events.APIGatewayV2HTTPResponse {
	b, _ := json.Marshal(r)
	return events.APIGatewayV2HTTPResponse{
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
