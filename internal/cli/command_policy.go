package cli

import (
	"strings"

	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/executor"
	"github.com/dedomorozoff/dmsh/internal/policy"
	"github.com/dedomorozoff/dmsh/internal/prompt"
)

// policyTarget returns the text the shell will actually run: a redundant
// same-shell wrapper is stripped by executor.Script. Policy and the allowlist
// must judge this text, otherwise `pwsh -Command "rm -rf build"` is judged as
// "pwsh" (a harmless-looking first token) while the inner script runs.
func policyTarget(shell, command string) string {
	command = strings.TrimSpace(command)
	script := strings.TrimSpace(executor.Script(shell, command))
	if script == "" {
		return command
	}
	return script
}

// commandPolicy evaluates both the raw command and the script that will run,
// and keeps the stricter decision: unwrapping may reveal a risk floor (the
// first token changes) or a danger pattern the wrapper hid.
func commandPolicy(shell, command string, suggested prompt.Risk, cfg *config.Config) policy.Decision {
	var danger, suspicious []string
	if cfg != nil {
		danger = cfg.DangerPatterns
		suspicious = cfg.SuspiciousPatterns
	}
	dec := policy.Evaluate(command, suggested, danger, suspicious)
	script := policyTarget(shell, command)
	if script == strings.TrimSpace(command) {
		return dec
	}
	inner := policy.Evaluate(script, suggested, danger, suspicious)
	if !inner.Allowed {
		if dec.Allowed {
			return policy.Decision{Allowed: false, Risk: prompt.RiskHigh, Reason: inner.Reason}
		}
		return dec
	}
	if dec.Allowed && riskOrder(inner.Risk) > riskOrder(dec.Risk) {
		dec.Risk = inner.Risk
	}
	return dec
}

// allowlistedScript reports whether the allowlist covers the command that
// actually runs. A wrapper is not a shortcut: `pwsh` in the allowlist must not
// auto-approve whatever script is passed through it.
func allowlistedScript(cfg *config.Config, shell, command string) bool {
	if cfg == nil {
		return false
	}
	return allowlisted(policyTarget(shell, command), cfg.Allowlist)
}
