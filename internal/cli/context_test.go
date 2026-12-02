package cli

import (
	"context"
	"testing"

	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/prompt"
)

func TestApproxTokensRoughlyQuarterBytes(t *testing.T) {
	if got := approxTokens(""); got != 0 {
		t.Fatalf("empty = %d", got)
	}
	if got := approxTokens("aaaa"); got != 1 {
		t.Fatalf("4 bytes = %d, want 1", got)
	}
	if got := approxTokens("aaaaaaaa"); got != 2 {
		t.Fatalf("8 bytes = %d, want 2", got)
	}
}

func TestCompactTurnsReplacesHistoryWithSummary(t *testing.T) {
	eng := &captureEngine{gen: "compact summary"}
	s := &session{cfg: config.Config{}, engine: eng, turns: []prompt.Turn{
		{User: "a", Assistant: "1"},
		{User: "b", Assistant: "2"},
	}}
	summary, err := s.compactTurns(context.Background())
	if err != nil {
		t.Fatalf("compactTurns: %v", err)
	}
	if summary != "compact summary" {
		t.Fatalf("summary = %q", summary)
	}
	if len(s.turns) != 1 || s.turns[0].Assistant != "compact summary" {
		t.Fatalf("turns after compact = %+v", s.turns)
	}
}

func TestTrimTurnsToBudgetKeepsMostRecent(t *testing.T) {
	turns := []prompt.Turn{
		{User: "old", Assistant: "old"},
		{User: "mid", Assistant: "mid"},
		{User: "recent", Assistant: "recent"},
	}
	got := trimTurnsToBudget(turns, 100000)
	if len(got) != 3 {
		t.Fatalf("big budget should keep all, got %d", len(got))
	}
	// A tiny budget keeps the most recent turn(s) that fit, never empties everything.
	got = trimTurnsToBudget(turns, 1)
	if len(got) == 0 {
		t.Fatalf("must keep at least the most recent turn: %+v", got)
	}
	if got[len(got)-1].User != "recent" {
		t.Fatalf("most recent must be last: %+v", got)
	}
}
