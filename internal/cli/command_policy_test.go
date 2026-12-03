package cli

import (
	"testing"

	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/prompt"
)

func TestPolicyTargetUnwrapsOnlyTheSameShell(t *testing.T) {
	tests := []struct {
		shell, command, want string
	}{
		{"pwsh", `pwsh -NoProfile -Command "mkdir demo"`, "mkdir demo"},
		{"powershell", `PowerShell.exe -Command "Write-Output ok"`, "Write-Output ok"},
		{"bash", `bash -c "echo hi"`, "echo hi"},
		{"bash", `pwsh -Command "echo hi"`, `pwsh -Command "echo hi"`},
		{"pwsh", "Get-ChildItem -Path .", "Get-ChildItem -Path ."},
	}
	for _, tt := range tests {
		if got := policyTarget(tt.shell, tt.command); got != tt.want {
			t.Fatalf("policyTarget(%q, %q) = %q, want %q", tt.shell, tt.command, got, tt.want)
		}
	}
}

// A shell in the allowlist used to auto-approve any script passed through it:
// the wrapper looked harmless while the inner command mutated the disk.
func TestAllowlistDoesNotCoverAWrappedScript(t *testing.T) {
	cfg := &config.Config{Shell: "pwsh", Allowlist: []string{"pwsh"}}
	resp := prompt.Response{Intent: prompt.IntentRunCommand, Command: `pwsh -Command "rm -rf build"`}
	dec := evaluatePolicy(resp, cfg)
	if !dec.Allowed {
		t.Fatalf("command must stay allowed, got %+v", dec)
	}
	if dec.Risk != prompt.RiskMedium {
		t.Fatalf("risk = %v, want medium: the allowlist must judge the inner script", dec.Risk)
	}

	// The same rule for a plain command keeps working.
	plain := prompt.Response{Intent: prompt.IntentRunCommand, Command: "pwsh -Command \"echo hi\""}
	cfg.Allowlist = []string{"echo hi"}
	if dec := evaluatePolicy(plain, cfg); dec.Risk != prompt.RiskLow {
		t.Fatalf("allowlisting the script itself must lower the risk, got %+v", dec)
	}
}

func TestPolicyJudgesTheScriptThatRuns(t *testing.T) {
	cfg := &config.Config{Shell: "pwsh"}
	resp := prompt.Response{Intent: prompt.IntentRunCommand, Command: `pwsh -Command "git push --force origin main"`}
	if dec := evaluatePolicy(resp, cfg); dec.Risk != prompt.RiskMedium {
		t.Fatalf("risk = %v, want medium for a mutating script behind a wrapper", dec.Risk)
	}

	blocked := prompt.Response{Intent: prompt.IntentRunCommand, Command: `pwsh -Command "Remove-Item -Recurse -Force C:\"`}
	if dec := evaluatePolicy(blocked, cfg); dec.Allowed {
		t.Fatalf("danger inside the wrapper must stay blocked: %+v", dec)
	}
}

func TestCommandPolicyKeepsTheStricterDecision(t *testing.T) {
	cfg := &config.Config{Shell: "bash"}
	dec := commandPolicy("bash", `bash -c "rm -rf /"`, prompt.RiskLow, cfg)
	if dec.Allowed {
		t.Fatalf("rm -rf / inside bash -c must be blocked: %+v", dec)
	}
	empty := commandPolicy("bash", "   ", prompt.RiskLow, cfg)
	if empty.Allowed {
		t.Fatalf("an empty command must be blocked: %+v", empty)
	}
}
