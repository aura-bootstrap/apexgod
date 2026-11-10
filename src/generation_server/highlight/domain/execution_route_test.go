package domain

import (
	"errors"
	"testing"
)

func TestExecutionRouteParsers(t *testing.T) {
	for _, value := range []string{"local", "cloud", "center"} {
		parsed, err := ParseModelExecution(value)
		if err != nil || parsed != ModelExecution(value) {
			t.Fatalf("ParseModelExecution(%q) = %q, %v", value, parsed, err)
		}
	}
	for _, value := range []string{"loopback", "highlight_api", "direct", "center"} {
		parsed, err := ParseScoreRoute(value)
		if err != nil || parsed != ScoreRoute(value) {
			t.Fatalf("ParseScoreRoute(%q) = %q, %v", value, parsed, err)
		}
	}
	for _, value := range []string{"user", "development"} {
		parsed, err := ParseExecutionClient(value)
		if err != nil || parsed != ExecutionClient(value) {
			t.Fatalf("ParseExecutionClient(%q) = %q, %v", value, parsed, err)
		}
	}
}

func TestExecutionRouteParsersRejectAmbiguousValues(t *testing.T) {
	for _, value := range []string{"", "LOCAL", "Cloud", " local", "local ", "unknown"} {
		if parsed, err := ParseModelExecution(value); !errors.Is(err, ErrInvalidModelExecution) || parsed != "" {
			t.Fatalf("ParseModelExecution(%q) = %q, %v", value, parsed, err)
		}
	}
	for _, value := range []string{"", "LOOPBACK", "Highlight_API", " loopback", "direct ", "unknown"} {
		if parsed, err := ParseScoreRoute(value); !errors.Is(err, ErrInvalidScoreRoute) || parsed != "" {
			t.Fatalf("ParseScoreRoute(%q) = %q, %v", value, parsed, err)
		}
	}
	for _, value := range []string{"", "dev", "USER", "Development", " user", "user ", "unknown"} {
		if parsed, err := ParseExecutionClient(value); !errors.Is(err, ErrInvalidExecutionClient) || parsed != "" {
			t.Fatalf("ParseExecutionClient(%q) = %q, %v", value, parsed, err)
		}
	}
}

func TestValidateExecutionRouteAllowsOnlyClientSpecificCombinations(t *testing.T) {
	for _, test := range []struct {
		name      string
		client    ExecutionClient
		execution ModelExecution
		route     ScoreRoute
	}{
		{name: "user center", client: ExecutionClientUser, execution: "center", route: "center"},
		{name: "development center", client: ExecutionClientDevelopment, execution: "center", route: "center"},
		{name: "user local", client: ExecutionClientUser, execution: ModelExecutionLocal, route: ScoreRouteLoopback},
		{name: "user cloud", client: ExecutionClientUser, execution: ModelExecutionCloud, route: ScoreRouteHighlightAPI},
		{name: "development local", client: ExecutionClientDevelopment, execution: ModelExecutionLocal, route: ScoreRouteLoopback},
		{name: "development cloud", client: ExecutionClientDevelopment, execution: ModelExecutionCloud, route: ScoreRouteDirect},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := ValidateExecutionRoute(test.client, test.execution, test.route); err != nil {
				t.Fatalf("valid route rejected: %v", err)
			}
		})
	}
}

func TestValidateExecutionRouteRejectsCrossClientAndMixedCombinations(t *testing.T) {
	for _, test := range []struct {
		name      string
		client    ExecutionClient
		execution ModelExecution
		route     ScoreRoute
	}{
		{name: "center loopback", client: ExecutionClientUser, execution: "center", route: ScoreRouteLoopback},
		{name: "local center", client: ExecutionClientUser, execution: ModelExecutionLocal, route: "center"},
		{name: "cloud center", client: ExecutionClientDevelopment, execution: ModelExecutionCloud, route: "center"},
		{name: "center direct", client: ExecutionClientDevelopment, execution: "center", route: ScoreRouteDirect},
		{name: "center cloud API", client: ExecutionClientUser, execution: "center", route: ScoreRouteHighlightAPI},
		{name: "user direct", client: ExecutionClientUser, execution: ModelExecutionCloud, route: ScoreRouteDirect},
		{name: "user local highlight API", client: ExecutionClientUser, execution: ModelExecutionLocal, route: ScoreRouteHighlightAPI},
		{name: "user cloud loopback", client: ExecutionClientUser, execution: ModelExecutionCloud, route: ScoreRouteLoopback},
		{name: "development highlight API", client: ExecutionClientDevelopment, execution: ModelExecutionCloud, route: ScoreRouteHighlightAPI},
		{name: "development local direct", client: ExecutionClientDevelopment, execution: ModelExecutionLocal, route: ScoreRouteDirect},
		{name: "development cloud loopback", client: ExecutionClientDevelopment, execution: ModelExecutionCloud, route: ScoreRouteLoopback},
		{name: "empty client", execution: ModelExecutionLocal, route: ScoreRouteLoopback},
		{name: "empty execution", client: ExecutionClientUser, route: ScoreRouteLoopback},
		{name: "empty route", client: ExecutionClientUser, execution: ModelExecutionLocal},
		{name: "unknown client", client: "dev", execution: ModelExecutionCloud, route: ScoreRouteDirect},
		{name: "unknown execution", client: ExecutionClientUser, execution: "LOCAL", route: ScoreRouteLoopback},
		{name: "unknown route", client: ExecutionClientUser, execution: ModelExecutionLocal, route: "LOCAL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := ValidateExecutionRoute(test.client, test.execution, test.route); err == nil {
				t.Fatal("invalid execution route accepted")
			}
		})
	}
	if err := ValidateExecutionRoute(ExecutionClientUser, ModelExecutionCloud, ScoreRouteDirect); !errors.Is(err, ErrInvalidExecutionRoute) {
		t.Fatalf("cross-client error = %v, want ErrInvalidExecutionRoute", err)
	}
}
