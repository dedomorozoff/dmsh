package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/prompt"
)

// finishStream must keep the tokens that are still queued when done wins the
// select: they are the end of the answer, not stale data.
func TestFinishStreamDrainsBufferedTokens(t *testing.T) {
	ch := make(chan tokenMsg, 300)
	var want strings.Builder
	for i := 0; i < 300; i++ {
		text := fmt.Sprintf("piece-%03d;", i)
		want.WriteString(text)
		ch <- tokenMsg{text: text}
	}
	want.WriteString("final buffer")

	msg := finishStream(ch, streamResult{tail: "final buffer"})
	if msg.tail != want.String() {
		t.Fatalf("tail lost streamed text:\n got: %q\nwant: %q", msg.tail, want.String())
	}
	select {
	case tok := <-ch:
		t.Fatalf("a token was left in the channel: %q", tok.text)
	default:
	}
}

// The regression: the completion is ready while hundreds of tokens are still
// buffered, so the select in waitForToken may pick done first. Every chunk
// must still reach the transcript, in order.
func TestStreamedTokensReachTranscriptWhenDoneIsReady(t *testing.T) {
	m := newTestTui()
	m.width, m.height = 100, 30
	m.state = tuiStreaming
	m.streaming = true
	m.tokenCh = make(chan tokenMsg, 300)
	m.streamDone = make(chan streamResult, 1)

	var want strings.Builder
	for i := 0; i < 300; i++ {
		text := fmt.Sprintf("chunk-%03d;", i)
		want.WriteString(text)
		m.tokenCh <- tokenMsg{text: text}
	}
	m.streamDone <- streamResult{
		resp: prompt.Response{Intent: prompt.IntentExplain, Explanation: "done"},
		tail: "-tail",
	}

	cmd := waitForToken(m.tokenCh, m.streamDone)
	for steps := 0; ; steps++ {
		if steps > 1000 {
			t.Fatal("the stream never completed")
		}
		msg := cmd()
		if msg == nil {
			t.Fatal("waitForToken returned nil before the completion")
		}
		mm, next := m.Update(msg)
		m = mm.(tuiModel)
		if _, ok := msg.(streamDoneMsg); ok {
			break
		}
		if next == nil {
			t.Fatal("the stream stopped without a completion message")
		}
		cmd = next
	}

	if got, wantText := m.content, want.String()+"-tail"; got != wantText {
		t.Fatalf("transcript lost streamed text:\n got: %q\nwant: %q", got, wantText)
	}
}

// The tail belongs to the answer: it must be printed before the completion
// drives the next step (here a clarification question).
func TestStreamDonePrintsTailBeforeTheAnswerFlow(t *testing.T) {
	m := newTestTui()
	m.streaming = true
	m.state = tuiStreaming
	mm, _ := m.Update(streamDoneMsg{
		tail: "the end of the answer",
		resp: prompt.Response{Intent: prompt.IntentAskClarification, Question: "which environment?"},
	})
	got := mm.(tuiModel)
	tail, question := strings.Index(got.content, "the end of the answer"), strings.Index(got.content, "which environment?")
	if tail < 0 || question < 0 {
		t.Fatalf("transcript is missing text (tail=%d question=%d):\n%s", tail, question, got.content)
	}
	if tail > question {
		t.Fatalf("the streamed tail was printed after the question:\n%s", got.content)
	}
}

// The writer buffers text between flushes; whatever is left when the model
// finishes must ride with the completion, not be dropped by a full channel.
func TestLLMStreamKeepsFinalBuffer(t *testing.T) {
	eng := &captureEngine{tokens: []string{`{"intent":"explain",`, `"explanation":"every last word"}`}}
	m := newTestTui()
	m.s = newToolSession(t, eng)
	m.width, m.height = 100, 30

	mm, cmd := m.startLLMStream("run", "explain it")
	m = mm
	for steps := 0; ; steps++ {
		if steps > 1000 {
			t.Fatal("the stream never completed")
		}
		msg := cmd()
		if msg == nil {
			t.Fatal("the stream delivered nil")
		}
		next, c := m.Update(msg)
		m = next.(tuiModel)
		if _, ok := msg.(streamDoneMsg); ok {
			break
		}
		if c == nil {
			t.Fatal("no command to continue the stream")
		}
		cmd = c
	}
	if !strings.Contains(m.content, "every last word") {
		t.Fatalf("the unflushed buffer was lost:\n%s", m.content)
	}
}

// blockingEngine streams nothing and waits for the cancellation: the only way
// such a stream can end is through done.
type blockingEngine struct{ started chan struct{} }

func (*blockingEngine) Generate(context.Context, string, string, llm.SamplingOptions) (string, error) {
	return "", nil
}

func (e *blockingEngine) Stream(ctx context.Context, _ string, _ string, _ llm.SamplingOptions, tokens chan<- string) error {
	close(e.started)
	<-ctx.Done()
	close(tokens)
	return ctx.Err()
}

func (*blockingEngine) Close() error { return nil }

// A cancelled stream must still deliver its completion, and finishing it must
// not wait for tokens that will never arrive. The watchdog only guards
// against a deadlock; the assertion does not depend on timing.
func TestCancelledStreamStillFinalizes(t *testing.T) {
	eng := &blockingEngine{started: make(chan struct{})}
	m := newTestTui()
	m.s = newToolSession(t, eng)
	m.width, m.height = 100, 30

	mm, cmd := m.startLLMStream("run", "long running")
	m = mm
	<-eng.started
	m.streamCancel()

	// The trailing newline may still flush as a token; only the completion
	// proves the stream finalized.
	result := make(chan tea.Msg, 1)
	go func() {
		for {
			msg := cmd()
			if _, ok := msg.(tokenMsg); ok {
				continue
			}
			result <- msg
			return
		}
	}()
	select {
	case msg := <-result:
		if _, ok := msg.(streamDoneMsg); !ok {
			t.Fatalf("stream ended with %T, want streamDoneMsg", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled stream did not finalize")
	}
}
