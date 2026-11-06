// highlightauth 是仅供 highlight API 通过 IAM InvokeFunction 调用的 Lambda。
// 不配置 Function URL；业务拒绝以响应 code 返回，不转成 Lambda FunctionError。
package main

import (
	"context"
	"log"

	"github.com/aws/aws-lambda-go/lambda"

	"fengshen-slicer/billingserver/internal/core"
)

var srv *core.Server

func main() {
	var err error
	srv, err = core.NewServerFromEnv(context.Background())
	if err != nil {
		log.Fatalf("highlightauth init: %v", err)
	}
	lambda.Start(handle)
}

func handle(ctx context.Context, req core.HighlightAuthRequest) core.HighlightAuthResponse {
	return srv.AuthorizeHighlight(ctx, req)
}
