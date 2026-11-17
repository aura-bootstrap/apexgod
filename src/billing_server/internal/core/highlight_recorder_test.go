package core_test

import (
	"context"
	"sync"

	"github.com/aws/smithy-go/middleware"
)

// highlightOperationRecorder 记录 DDB 操作名,供高光链路「禁 Scan、直键读」断言。
type highlightOperationRecorder struct {
	mu    sync.Mutex
	names []string
}

func (r *highlightOperationRecorder) record(stack *middleware.Stack) error {
	return stack.Initialize.Add(middleware.InitializeMiddlewareFunc(
		"highlight-operation-recorder",
		func(ctx context.Context, input middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
			r.mu.Lock()
			r.names = append(r.names, middleware.GetOperationName(ctx))
			r.mu.Unlock()
			return next.HandleInitialize(ctx, input)
		},
	), middleware.Before)
}

func (r *highlightOperationRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names = nil
}

func (r *highlightOperationRecorder) count(name string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, operation := range r.names {
		if operation == name {
			count++
		}
	}
	return count
}