package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/prompt"
)

// reservedSystemTokens оставляет место для системного промпта и контракта,
// которые добавляются после сборки RecentTurns.
const reservedSystemTokens = 512

// approxTokens грубо оценивает число токенов для бюджета. Удалённые провайдеры
// не отдают токенизатор; ~4 байта на токен — консервативный общий знаменатель.
func approxTokens(s string) int {
	if s == "" {
		return 0
	}
	return (len(s) + 3) / 4
}

func turnTokens(t prompt.Turn) int {
	return approxTokens(t.User) + approxTokens(t.Assistant)
}

// trimTurnsToBudget оставляет самые свежие turn'ы, помещающиеся в budget
// токенов. Последний turn всегда сохраняется, даже если он сам превышает бюджет.
func trimTurnsToBudget(turns []prompt.Turn, budget int) []prompt.Turn {
	if len(turns) == 0 {
		return nil
	}
	if budget <= 0 {
		return turns[len(turns)-1:]
	}
	// Walk newest to oldest, then reverse.
	var picked []prompt.Turn
	used := 0
	for i := len(turns) - 1; i >= 0; i-- {
		cost := turnTokens(turns[i])
		if len(picked) > 0 && used+cost > budget {
			break
		}
		picked = append(picked, turns[i])
		used += cost
	}
	for i, j := 0, len(picked)-1; i < j; i, j = i+1, j-1 {
		picked[i], picked[j] = picked[j], picked[i]
	}
	return picked
}

// contextBudget оценивает, сколько токенов можно потратить на историю.
func (s *session) contextBudget(userInput string) int {
	ctxSize := s.cfg.CtxSize
	if ctxSize <= 0 {
		ctxSize = 4096
	}
	outReserve := s.cfg.MaxTokens
	if outReserve <= 0 {
		outReserve = 512
	}
	budget := ctxSize - outReserve - reservedSystemTokens
	budget -= approxTokens(userInput)
	budget -= approxTokens(s.stdinCtx)
	return budget
}

// turnsForPrompt возвращает подмножество истории, помещающееся в бюджет.
func (s *session) turnsForPrompt(userInput string) []prompt.Turn {
	s.mu.Lock()
	turns := append([]prompt.Turn(nil), s.turns...)
	s.mu.Unlock()
	return trimTurnsToBudget(turns, s.contextBudget(userInput))
}

func renderTurns(turns []prompt.Turn) string {
	var b strings.Builder
	for _, t := range turns {
		fmt.Fprintf(&b, "User: %s\nAssistant: %s\n", t.User, t.Assistant)
	}
	return b.String()
}

// compactTurns сворачивает историю в один turn с компактным summary.
func (s *session) compactTurns(ctx context.Context) (string, error) {
	s.mu.Lock()
	turns := append([]prompt.Turn(nil), s.turns...)
	s.mu.Unlock()
	if len(turns) <= 1 {
		return "nothing to compact", nil
	}
	sys := "Summarize this dmsh conversation into a compact note preserving the task, decisions, file paths, commands, results and pending steps. Plain text, no JSON, no preamble."
	opts := llm.SamplingOptions{MaxTokens: s.cfg.MaxTokens, Temperature: s.cfg.Temperature, TopP: s.cfg.TopP}
	if s.engine == nil {
		return "", fmt.Errorf("no engine loaded")
	}
	summary, err := s.engine.Generate(ctx, sys, renderTurns(turns), opts)
	if err != nil {
		return "", err
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		summary = renderTurns(turns)
	}
	s.mu.Lock()
	s.turns = []prompt.Turn{{User: "[compacted conversation summary]", Assistant: summary}}
	s.mu.Unlock()
	return summary, nil
}

func (s *session) contextInfo(userInput string) string {
	s.mu.Lock()
	stored := len(s.turns)
	turnsCopy := append([]prompt.Turn(nil), s.turns...)
	s.mu.Unlock()
	sent := trimTurnsToBudget(turnsCopy, s.contextBudget(userInput))
	var b strings.Builder
	fmt.Fprintf(&b, "ctx_size: %d tokens\n", s.cfg.CtxSize)
	fmt.Fprintf(&b, "max_tokens: %d\n", s.cfg.MaxTokens)
	fmt.Fprintf(&b, "turns_stored: %d\n", stored)
	fmt.Fprintf(&b, "turns_sent: %d\n", len(sent))
	fmt.Fprintf(&b, "approx_user: %d tokens\n", approxTokens(userInput))
	fmt.Fprintf(&b, "approx_stdin: %d tokens\n", approxTokens(s.stdinCtx))
	fmt.Fprintf(&b, "approx_turns_sent: %d tokens\n", sumTurnTokens(sent))
	fmt.Fprintf(&b, "turn_budget: %d tokens\n", s.contextBudget(userInput))
	fmt.Fprintf(&b, "provider: %s model: %s\n", s.provider, s.cfg.RemoteModel)
	return b.String()
}

func sumTurnTokens(turns []prompt.Turn) int {
	n := 0
	for _, t := range turns {
		n += turnTokens(t)
	}
	return n
}
