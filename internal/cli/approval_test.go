package cli

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/prompt"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

type recordingApprover struct {
	req    approvalRequest
	answer approvalAnswer
	calls  int
}

func (a *recordingApprover) Approve(_ context.Context, req approvalRequest) approvalAnswer {
	a.calls++
	a.req = req
	return a.answer
}

// В TUI нет LineReader: средний риск должен спросить через approver, а не
// возвращать модели отказ «запросите подтверждение в JSON».
func TestRunCommandToolUsesApprover(t *testing.T) {
	s := newToolSession(t, &captureEngine{})
	// Делаем безобидную команду среднего риска, чтобы подтверждение было нужно,
	// но выполнение не меняло систему.
	s.cfg.SuspiciousPatterns = []string{`\becho\b`}
	ap := &recordingApprover{answer: approvalAnswer{OK: true}}
	s.approver = ap

	call := llm.ToolCall{
		ID:        "c1",
		Name:      tools.NameRunCommand,
		Arguments: `{"command":"echo approved"}`,
	}
	var out strings.Builder
	res := decodeToolResult(t, s.runCommandTool(context.Background(), call, &out))
	if !res.OK {
		t.Fatalf("approved command must run: %+v", res)
	}
	if ap.calls != 1 || ap.req.Kind != approvalCommand || ap.req.Text != "echo approved" {
		t.Fatalf("approver got %d calls, request = %+v", ap.calls, ap.req)
	}
}

func TestRunCommandToolReportsDeclinedApproval(t *testing.T) {
	s := newToolSession(t, &captureEngine{})
	s.cfg.SuspiciousPatterns = []string{`\becho\b`}
	s.approver = &recordingApprover{answer: approvalAnswer{OK: false}}

	call := llm.ToolCall{ID: "c1", Name: tools.NameRunCommand, Arguments: `{"command":"echo denied"}`}
	var out strings.Builder
	res := decodeToolResult(t, s.runCommandTool(context.Background(), call, &out))
	if res.OK {
		t.Fatalf("declined command must not run: %+v", res)
	}
	if !strings.Contains(res.Error, "declined") {
		t.Fatalf("the model must see why: %+v", res)
	}
}

func TestAskToolUsesApproverInTUI(t *testing.T) {
	s := newToolSession(t, &captureEngine{})
	s.input = nil
	s.approver = &recordingApprover{answer: approvalAnswer{OK: true, Text: "postgres"}}

	call := llm.ToolCall{ID: "a1", Name: tools.NameAsk, Arguments: `{"question":"Which database?","choices":["sqlite","postgres"]}`}
	var out strings.Builder
	res := decodeToolResult(t, s.runAskTool(call, &out))
	if !res.OK || res.Content != "postgres" {
		t.Fatalf("ask result = %+v, want postgres", res)
	}
}

func TestTuiApproverWaitsForModalAnswer(t *testing.T) {
	msgs := make(chan toolApprovalMsg, 1)
	h := &sendHolder{fn: func(msg tea.Msg) {
		m, ok := msg.(toolApprovalMsg)
		if !ok {
			t.Errorf("unexpected message %T", msg)
			return
		}
		msgs <- m
	}}
	a := &tuiApprover{send: h}
	done := make(chan approvalAnswer, 1)
	go func() {
		done <- a.Approve(context.Background(), approvalRequest{Kind: approvalCommand, Text: "rm -f x"})
	}()

	msg := <-msgs
	if msg.req.Text != "rm -f x" {
		t.Fatalf("modal request = %+v", msg.req)
	}
	msg.reply <- approvalAnswer{OK: true}
	ans := <-done
	if !ans.OK {
		t.Fatalf("approver returned %+v", ans)
	}
}

func TestToolApprovalMsgOpensModal(t *testing.T) {
	reply := make(chan approvalAnswer, 1)
	m := newTestTui()
	mm, _ := m.Update(toolApprovalMsg{
		req:   approvalRequest{Kind: approvalCommand, Text: "rm -f x", Risk: prompt.RiskHigh},
		reply: reply,
	})
	got := mm.(tuiModel)
	if got.state != tuiToolApproving {
		t.Fatalf("state = %d, want tuiToolApproving", got.state)
	}
	if got.pendingApproval == nil || got.pendingApproval.Text != "rm -f x" {
		t.Fatalf("pending approval = %+v", got.pendingApproval)
	}
}

func TestToolApprovalKeysAnswerTheToolLoop(t *testing.T) {
	t.Run("y approves", func(t *testing.T) {
		reply := make(chan approvalAnswer, 1)
		m := newTestTui().openToolApproval(approvalRequest{
			Kind: approvalCommand, Text: "rm -f x", Risk: prompt.RiskHigh,
		}, reply)
		got := press(m, tea.KeyPressMsg{Text: "y", Code: 'y'})
		ans := <-reply
		if !ans.OK || got.state == tuiToolApproving {
			t.Fatalf("answer = %+v, state = %d", ans, got.state)
		}
	})
	t.Run("enter cancels", func(t *testing.T) {
		reply := make(chan approvalAnswer, 1)
		m := newTestTui().openToolApproval(approvalRequest{
			Kind: approvalCommand, Text: "rm -f x", Risk: prompt.RiskHigh,
		}, reply)
		got := press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
		ans := <-reply
		if ans.OK || got.state == tuiToolApproving {
			t.Fatalf("answer = %+v, state = %d", ans, got.state)
		}
	})
	t.Run("ask submits typed answer", func(t *testing.T) {
		reply := make(chan approvalAnswer, 1)
		m := newTestTui().openToolApproval(approvalRequest{
			Kind: approvalAsk, Text: "Which database?", Choices: []string{"sqlite", "postgres"},
		}, reply)
		m.input = "postgres"
		got := press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
		ans := <-reply
		if !ans.OK || ans.Text != "postgres" || got.state == tuiToolApproving {
			t.Fatalf("answer = %+v, state = %d", ans, got.state)
		}
	})
}

func TestToolApprovalFilePatchModalShowsDiffAndApplies(t *testing.T) {
	reply := make(chan approvalAnswer, 1)
	m := newTestTui().openToolApproval(approvalRequest{
		Kind: approvalFilePatch, Text: "a.txt", Reason: "file edit",
		Diff: "@@ -1 +1 @@\n-old\n+new",
	}, reply)
	box := m.toolApprovalModal()
	rendered := strings.Join(box.rows, "\n")
	for _, want := range []string{"file: a.txt", "-old", "+new", "[ apply ]", "[ cancel ]"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("modal missing %q:\n%s", want, rendered)
		}
	}
	got := press(m, tea.KeyPressMsg{Text: "y", Code: 'y'})
	ans := <-reply
	if !ans.OK || got.state == tuiToolApproving {
		t.Fatalf("answer = %+v state=%d", ans, got.state)
	}
}

func TestTuiApproverStopsOnCanceledContext(t *testing.T) {
	h := &sendHolder{fn: func(tea.Msg) {}}
	a := &tuiApprover{send: h}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ans := a.Approve(ctx, approvalRequest{Kind: approvalAsk, Text: "Which?"})
	if ans.Err != context.Canceled {
		t.Fatalf("error = %v, want context.Canceled", ans.Err)
	}
}
