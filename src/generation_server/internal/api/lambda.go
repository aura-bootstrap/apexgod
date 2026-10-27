package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/aws/aws-lambda-go/events"
)

func (s *Server) HandleLambda(ctx context.Context, event events.LambdaFunctionURLRequest) (events.LambdaFunctionURLResponse, error) {
	body := []byte(event.Body)
	if event.IsBase64Encoded {
		decoded, err := base64.StdEncoding.DecodeString(event.Body)
		if err != nil {
			return events.LambdaFunctionURLResponse{StatusCode: http.StatusBadRequest, Body: `{"error":{"code":"INVALID_REQUEST","message":"invalid base64 body"}}`}, nil
		}
		body = decoded
	}
	path := event.RawPath
	if path == "" {
		path = event.RequestContext.HTTP.Path
	}
	if path == "" {
		path = "/"
	}
	target := path
	if event.RawQueryString != "" {
		target += "?" + event.RawQueryString
	}
	request, err := http.NewRequestWithContext(ctx, event.RequestContext.HTTP.Method, target, bytes.NewReader(body))
	if err != nil {
		return events.LambdaFunctionURLResponse{}, err
	}
	for name, value := range event.Headers {
		request.Header.Set(name, value)
	}
	request.RemoteAddr = event.RequestContext.HTTP.SourceIP + ":0"
	recorder := httptest.NewRecorder()
	s.ServeHTTP(recorder, request)
	result := recorder.Result()
	headers := make(map[string]string, len(result.Header))
	for name, values := range result.Header {
		headers[strings.ToLower(name)] = strings.Join(values, ",")
	}
	return events.LambdaFunctionURLResponse{
		StatusCode: result.StatusCode, Headers: headers,
		Body: recorder.Body.String(), IsBase64Encoded: false,
	}, nil
}
