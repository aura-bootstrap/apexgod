package domain

import (
	"errors"
	"testing"
)

func TestExecutionRouteParsersAcceptOnlyCenter(t *testing.T) {
	execution, err := ParseModelExecution("center")
	if err != nil || execution != ModelExecutionCenter {
		t.Fatalf("ParseModelExecution(center) = %q, %v", execution, err)
	}
	route, err := ParseScoreRoute("center")
	if err != nil || route != ScoreRouteCenter {
		t.Fatalf("ParseScoreRoute(center) = %q, %v", route, err)
	}
}

func TestExecutionRouteParsersRejectEveryHistoricalValue(t *testing.T) {
	for _, value := range []string{"", "local", "cloud", "LOCAL", "Cloud", " center", "center ", "unknown"} {
		if parsed, err := ParseModelExecution(value); !errors.Is(err, ErrInvalidModelExecution) || parsed != "" {
			t.Fatalf("ParseModelExecution(%q) = %q, %v", value, parsed, err)
		}
	}
	for _, value := range []string{"", "loopback", "highlight_api", "direct", "LOOPBACK", "Highlight_API", " center", "center ", "unknown"} {
		if parsed, err := ParseScoreRoute(value); !errors.Is(err, ErrInvalidScoreRoute) || parsed != "" {
			t.Fatalf("ParseScoreRoute(%q) = %q, %v", value, parsed, err)
		}
	}
}

func TestValidateExecutionRouteAllowsOnlyCenterPair(t *testing.T) {
	if err := ValidateExecutionRoute(ModelExecutionCenter, ScoreRouteCenter); err != nil {
		t.Fatalf("center/center 被拒绝: %v", err)
	}
}

func TestValidateExecutionRouteRejectsEveryNonCenterCombination(t *testing.T) {
	for _, test := range []struct {
		name      string
		execution ModelExecution
		route     ScoreRoute
	}{
		{name: "local loopback", execution: "local", route: "loopback"},
		{name: "cloud highlight api", execution: "cloud", route: "highlight_api"},
		{name: "cloud direct", execution: "cloud", route: "direct"},
		{name: "center loopback", execution: ModelExecutionCenter, route: "loopback"},
		{name: "center highlight api", execution: ModelExecutionCenter, route: "highlight_api"},
		{name: "center direct", execution: ModelExecutionCenter, route: "direct"},
		{name: "local center", execution: "local", route: ScoreRouteCenter},
		{name: "cloud center", execution: "cloud", route: ScoreRouteCenter},
		{name: "empty execution", route: ScoreRouteCenter},
		{name: "empty route", execution: ModelExecutionCenter},
		{name: "both empty"},
		{name: "case folded", execution: "Center", route: "Center"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := ValidateExecutionRoute(test.execution, test.route); err == nil {
				t.Fatal("非 center 执行路由被接受")
			}
		})
	}
}
