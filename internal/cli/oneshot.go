package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/dedomorozoff/dmsh/internal/executor"
	"github.com/dedomorozoff/dmsh/internal/prompt"
	"github.com/dedomorozoff/dmsh/internal/tools"
	"github.com/spf13/cobra"
)

// runOneShot обрабатывает одиночный запрос без подкоманды:
// dmsh "покажи последние 20 строк лога"
// Поддерживает pipe: cat error.log | dmsh "что здесь не так?"
func runOneShot(cmd *cobra.Command, rf *rootFlags, input string) error {
	s, err := newSession(rf.cfg)
	if err != nil {
		return err
	}
	defer s.close()
	if err := s.setupDebug(rf.debug, rf.debugFile); err != nil {
		return err
	}
	s.setSessionName(rf.sessionName)
	s.setAutoYes(rf.autoYes)
	if !rf.jsonOut {
		s.printNotice(cmd.ErrOrStderr())
	}

	// Читаем stdin если он не TTY (pipe-режим)
	stdin := cmd.InOrStdin()
	if f, ok := stdin.(*os.File); ok && !isTerminal(f) {
		data, readErr := io.ReadAll(f)
		if readErr == nil && len(data) > 0 {
			const maxStdin = 8 * 1024 // 8 КБ
			text := strings.TrimSpace(string(data))
			if len(text) > maxStdin {
				text = text[:maxStdin] + "\n...[truncated]"
			}
			s.stdinCtx = text
			// stdin уже израсходован на контекст — задать пользователю
			// вопрос во время работы инструментов больше нечем. Убираем
			// ask из схем, чтобы модель не тратила шаг впустую.
			s.tools.Unregister(tools.NameAsk)
		}
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	out, errW := cmd.OutOrStdout(), cmd.ErrOrStderr()
	if rf.jsonOut {
		out = io.Discard
	} else {
		s.SetInput(NewBufioReader(cmd.InOrStdin()))
	}
	resp, err := askWithFollowUp(ctx, s, "run", input, out, errW)
	if err != nil {
		if errors.Is(err, errCancelQuestion) {
			if rf.jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]any{"cancelled": true})
			}
			fmt.Fprintln(cmd.OutOrStdout(), "(cancelled)")
			return nil
		}
		return err
	}

	dec := evaluatePolicy(resp, &rf.cfg)
	if rf.jsonOut {
		out := map[string]any{
			"ok":       true,
			"response": resp,
			"policy": map[string]any{
				"allowed": dec.Allowed,
				"risk":    dec.Risk,
				"reason":  dec.Reason,
			},
			"executable": hasExecutableCommand(resp),
			"executed":   false,
		}
		if resp.Intent == prompt.IntentAskClarification {
			out["needs_input"] = true
		}
		return writeJSON(cmd.OutOrStdout(), out)
	}

	if !hasExecutableCommand(resp) {
		return nil
	}
	if rf.cfg.DryRun {
		fmt.Fprintln(cmd.OutOrStdout(), dryRunNotice)
		return nil
	}
	if !dec.Allowed {
		reason := strings.TrimSpace(dec.Reason)
		if reason == "" {
			reason = "security policy"
		}
		fmt.Fprintf(cmd.OutOrStdout(), "(blocked by security policy: %s)\n", reason)
		return nil
	}
	// Multi-step `steps` contract: execute in order through the shared path.
	if len(resp.Steps) > 0 {
		return runCommandWithCorrection(ctx, s, rf, resp, out, errW)
	}
	if rf.preview {
		ok, err := previewAndConfirm(cmd.OutOrStdout(), s, resp.Command, dec.Risk)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(cmd.OutOrStdout(), "(cancelled)")
			return nil
		}
	} else if dec.Risk != prompt.RiskLow || resp.NeedsConfirmation {
		ok, err := s.confirmOK(cmd.OutOrStdout(), "execute?")
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(cmd.OutOrStdout(), "(cancelled)")
			return nil
		}
	}
	if handled, _, err := runBuiltin(resp.Command, cmd.OutOrStdout(), cmd.ErrOrStderr(), s.recent); handled {
		s.auditBuiltin(resp.Command)
		if err != nil {
			return err
		}
		s.addRecent(resp.Command)
		return nil
	}

	res := executor.RunInteractive(ctx, rf.cfg.Shell, resp.Command)
	s.addRecent(resp.Command)
	s.audit(resp.Command, "llm", dec, res)
	if res.Stdout != "" {
		fmt.Fprint(cmd.OutOrStdout(), res.Stdout)
	}
	if res.Stderr != "" {
		fmt.Fprint(cmd.ErrOrStderr(), res.Stderr)
	}
	if res.Err != nil {
		return &ExitError{Code: res.ExitCode, Err: res.Err}
	}
	return nil
}
