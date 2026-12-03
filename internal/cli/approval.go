package cli

import (
	"context"
	"errors"

	tea "charm.land/bubbletea/v2"
	"github.com/dedomorozoff/dmsh/internal/prompt"
)

// approvalKind distinguishes a shell command, a plugin and a user question.
type approvalKind string

const (
	approvalCommand   approvalKind = "command"
	approvalPlugin    approvalKind = "plugin"
	approvalMCP       approvalKind = "mcp"
	approvalAsk       approvalKind = "ask"
	approvalFilePatch approvalKind = "file_patch"
)

// approvalRequest — что показывать пользователю, когда инструмент хочет
// подтверждения или ответа. Risk пуст для вопросов.
type approvalRequest struct {
	Kind    approvalKind
	Text    string
	Risk    prompt.Risk
	Reason  string
	Choices []string
	Diff    string
}

type approvalAnswer struct {
	OK   bool
	Text string
	Err  error
}

type toolApprover interface {
	Approve(ctx context.Context, req approvalRequest) approvalAnswer
}

// sendHolder хранит Program.Send: tuiModel копируется по значению, а указатель
// переживает копирование и доступен из горутины tool-цикла.
type sendHolder struct {
	fn func(tea.Msg)
}

type tuiApprover struct {
	send *sendHolder
}

type toolApprovalMsg struct {
	req   approvalRequest
	reply chan approvalAnswer
}

// Approve отправляет запрос в модалку и ждёт ответа или отмены контекста.
func (a *tuiApprover) Approve(ctx context.Context, req approvalRequest) approvalAnswer {
	if a == nil || a.send == nil || a.send.fn == nil {
		return approvalAnswer{OK: false, Err: errors.New("no TUI dialog available")}
	}
	reply := make(chan approvalAnswer, 1)
	a.send.fn(toolApprovalMsg{req: req, reply: reply})
	select {
	case ans := <-reply:
		return ans
	case <-ctx.Done():
		return approvalAnswer{OK: false, Err: ctx.Err()}
	}
}
