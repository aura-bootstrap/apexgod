package domain

import "errors"

// ModelExecution 与 ScoreRoute 只剩 center 单值:所有模型推理一律经客户端模型中心,
// 不存在按 provider、base URL 或客户端渠道推断的第二条路径。
type ModelExecution string

const ModelExecutionCenter ModelExecution = "center"

type ScoreRoute string

const ScoreRouteCenter ScoreRoute = "center"

var (
	ErrInvalidModelExecution = errors.New("invalid highlight model execution")
	ErrInvalidScoreRoute     = errors.New("invalid highlight score route")
)

func ParseModelExecution(value string) (ModelExecution, error) {
	execution := ModelExecution(value)
	if execution != ModelExecutionCenter {
		return "", ErrInvalidModelExecution
	}
	return execution, nil
}

func ParseScoreRoute(value string) (ScoreRoute, error) {
	route := ScoreRoute(value)
	if route != ScoreRouteCenter {
		return "", ErrInvalidScoreRoute
	}
	return route, nil
}

func ValidateExecutionRoute(execution ModelExecution, route ScoreRoute) error {
	if _, err := ParseModelExecution(string(execution)); err != nil {
		return err
	}
	if _, err := ParseScoreRoute(string(route)); err != nil {
		return err
	}
	return nil
}
