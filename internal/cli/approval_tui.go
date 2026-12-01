package cli

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/dedomorozoff/dmsh/internal/prompt"
)

const toolApprovalTitle = "tool"

func colorizeDiffLine(line string, width int) string {
	var color string
	switch {
	case strings.HasPrefix(line, "+"):
		color = colorGreen
	case strings.HasPrefix(line, "-"):
		color = colorRed
	case strings.HasPrefix(line, "@@"):
		color = colorCyan
	default:
		color = colorGray
	}
	return fitWidth("  "+color+line+colorReset, width)
}

// openToolApproval приостанавливает tool-цикл и открывает окно. prevState
// возвращается после ответа: стрим, который ждёт подтверждения, продолжается.
func (m tuiModel) openToolApproval(req approvalRequest, reply chan approvalAnswer) tuiModel {
	r := req
	m.pendingApproval = &r
	m.approvalReply = reply
	m.approvalPrev = m.state
	m.state = tuiToolApproving
	m.input = ""
	m.cursorPos = 0
	return m
}

// resolveToolApproval возвращает ответ в горутину инструмента и закрывает окно.
func (m tuiModel) resolveToolApproval(ans approvalAnswer) tuiModel {
	if m.approvalReply != nil {
		m.approvalReply <- ans
		m.approvalReply = nil
	}
	m.pendingApproval = nil
	m.state = m.approvalPrev
	if m.state == tuiToolApproving || m.state == tuiConfirming {
		m.state = tuiIdle
	}
	if m.streaming {
		m.state = tuiStreaming
	}
	m.input = ""
	m.cursorPos = 0
	return m
}

func (m tuiModel) toolApprovalModal() modalBox {
	req := m.pendingApproval
	if req == nil {
		return modalBox{}
	}
	if req.Kind == approvalFilePatch {
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			reason = "apply file change"
		}
		rows := []string{
			fitWidth(fmt.Sprintf("  file: %s%s", req.Text, colorReset), m.width),
			fitWidth(fmt.Sprintf("  %swhy: %s%s", colorGray, reason, colorReset), m.width),
			"",
		}
		for _, line := range strings.Split(req.Diff, "\n") {
			rows = append(rows, colorizeDiffLine(line, m.width))
		}
		rows = append(rows,
			fmt.Sprintf("  %s[ apply ]%s    %sy%s", colorYellow+colorBold, colorReset, colorGray, colorReset),
			fmt.Sprintf("  %s[ cancel ]%s   %sn / Enter / Esc%s", colorGray, colorReset, colorGray, colorReset),
		)
		return modalBox{title: toolApprovalTitle + ": file", rows: rows, cursorX: 3, cursorY: len(rows) - 1}
	}
	if req.Kind == approvalAsk {
		choices := strings.Join(req.Choices, ", ")
		if choices == "" {
			choices = "(free text)"
		}
		rows := []string{
			fitWidth(fmt.Sprintf("  q: %s%s", req.Text, colorReset), m.width),
			fitWidth(fmt.Sprintf("  %schoices: %s%s", colorGray, choices, colorReset), m.width),
			fitWidth(fmt.Sprintf("  > %s%s", m.input, colorReset), m.width),
			fmt.Sprintf("  %s[ answer ]%s  %sEnter%s", colorYellow+colorBold, colorReset, colorGray, colorReset),
			fmt.Sprintf("  %s[ cancel ]%s %sEsc%s", colorGray, colorReset, colorGray, colorReset),
		}
		return modalBox{title: toolApprovalTitle + ": ask", rows: rows, cursorX: 3, cursorY: 3}
	}

	risk := req.Risk
	if risk == "" {
		risk = prompt.RiskMedium
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "the model asked to confirm this action"
	}
	rows := []string{
		fmt.Sprintf("  %s%s risk · needs confirmation%s", riskColor(risk), risk, colorReset),
		fitWidth(fmt.Sprintf("  $ %s%s", renderCommand(req.Text), colorReset), m.width),
		fitWidth(fmt.Sprintf("  %swhy: %s%s", colorGray, reason, colorReset), m.width),
		fmt.Sprintf("  %s[ run ]%s      %sy%s", colorYellow+colorBold, colorReset, colorGray, colorReset),
		fmt.Sprintf("  %s[ cancel ]%s    %sn / Enter / Esc%s", colorGray, colorReset, colorGray, colorReset),
	}
	return modalBox{title: toolApprovalTitle + ": confirm", rows: rows, cursorX: 3, cursorY: 4}
}

func (m tuiModel) handleToolApprovalKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	req := m.pendingApproval
	if req == nil {
		return m, nil
	}
	if req.Kind == approvalAsk {
		switch msg.Code {
		case tea.KeyEnter:
			answer := strings.TrimSpace(m.input)
			if answer == "" {
				return m.resolveToolApproval(approvalAnswer{OK: false}), nil
			}
			return m.resolveToolApproval(approvalAnswer{OK: true, Text: answer}), nil
		case tea.KeyEscape:
			return m.resolveToolApproval(approvalAnswer{OK: false}), nil
		case tea.KeyBackspace:
			m.deleteBackward()
			return m, nil
		}
		if isInputKey(msg) {
			m.insertInput(msg.Text)
		}
		return m, nil
	}

	switch strings.ToLower(msg.String()) {
	case "y", "yes":
		return m.resolveToolApproval(approvalAnswer{OK: true}), nil
	case "n", "no", "enter", "esc", "escape", "ctrl+c":
		return m.resolveToolApproval(approvalAnswer{OK: false}), nil
	}
	switch msg.Code {
	case tea.KeyEnter, tea.KeyEscape:
		return m.resolveToolApproval(approvalAnswer{OK: false}), nil
	}
	return m, nil
}
