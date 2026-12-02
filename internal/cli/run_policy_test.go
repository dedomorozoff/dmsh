package cli

import (
	"bytes"
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/prompt"
)

func TestCommandLimitsFromConfig(t *testing.T) {
	cfg := &config.Config{CommandTimeoutSec: 7, MaxOutputBytes: 99}
	got := commandLimits(cfg)
	if got.Timeout != 7*time.Second || got.MaxOutputBytes != 99 {
		t.Fatalf("commandLimits = %+v, want 7s/99", got)
	}
}

// Контракт модели включает risk_level, но он не должен ослаблять ворота:
// деструктивная команда с "low" обязана требовать подтверждения.
func TestEvaluatePolicyDoesNotTrustModelLowRisk(t *testing.T) {
	resp := prompt.Response{
		Intent:  prompt.IntentRunCommand,
		Risk:    prompt.RiskLow,
		Command: "rm -f report.txt",
	}
	dec := evaluatePolicy(resp, &config.Config{})
	if !dec.Allowed {
		t.Fatalf("rm -f report.txt should be allowed with confirmation: %+v", dec)
	}
	if dec.Risk != prompt.RiskMedium {
		t.Fatalf("risk = %s, want medium", dec.Risk)
	}
}

// Таймаут должен быть виден пользователю и не запускать автокоррекцию:
// иначе модель получит ошибку и попробует ещё одну долгую команду.
func TestRunCommandWithCorrectionReportsTimeout(t *testing.T) {
	command := "sleep 30"
	shell := "/bin/sh"
	if runtime.GOOS == "windows" {
		command = "Start-Sleep -Seconds 30"
		shell = "powershell"
	}
	cfg := config.Default()
	cfg.DryRun = false
	cfg.CommandTimeoutSec = 1
	cfg.Shell = shell
	cfg.HistoryFile = ""
	cfg.AuditFile = ""
	rf := &rootFlags{cfg: cfg}
	s := &session{cfg: cfg, engine: &captureEngine{}}

	resp := prompt.Response{Intent: prompt.IntentRunCommand, Command: command, Risk: prompt.RiskLow}
	var out strings.Builder
	start := time.Now()
	if err := runCommandWithCorrection(context.Background(), s, rf, resp, &out, &out); err != nil {
		t.Fatalf("runCommandWithCorrection: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("timeout was not enforced: %s", elapsed)
	}
	if !strings.Contains(out.String(), "timed out") {
		t.Fatalf("output must explain the timeout: %q", out.String())
	}
}

// Счётчик автокоррекции читается /stats из другого потока: инкремент обязан
// идти через мьютекс сессии. Проверяется под -race.
func TestRunCommandWithCorrectionErrorsFixIsRaceFree(t *testing.T) {
	cfg := config.Default()
	cfg.DryRun = false
	cfg.HistoryFile = ""
	cfg.AuditFile = ""
	cfg.Shell = "/bin/sh"
	command := "false"
	if runtime.GOOS == "windows" {
		cfg.Shell = "powershell"
		command = "cmd /c exit 7"
	}
	rf := &rootFlags{cfg: cfg}
	eng := &captureEngine{tokens: []string{`{"intent":"explain","explanation":"done"}`}}
	s := &session{cfg: cfg, engine: eng}
	resp := prompt.Response{Intent: prompt.IntentRunCommand, Command: command, Risk: prompt.RiskLow}

	done := make(chan error, 1)
	go func() {
		var out bytes.Buffer
		done <- runCommandWithCorrection(context.Background(), s, rf, resp, &out, &out)
	}()
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				_ = s.statsSnapshot()
			}
		}
	}()
	err := <-done
	close(stop)
	if err != nil {
		t.Fatalf("runCommandWithCorrection: %v", err)
	}
	if got := s.statsSnapshot().ErrorsFix; got != 1 {
		t.Fatalf("ErrorsFix = %d, want 1", got)
	}
}

// Многошаговый `steps` контракт: шаги идут по одному через общие ворота,
// в порядке, остановка на первой ошибке.
func TestRunCommandWithCorrectionExecutesStepsInOrder(t *testing.T) {
	cfg := config.Default()
	cfg.DryRun = false
	cfg.HistoryFile = ""
	cfg.AuditFile = ""
	cfg.Shell = "/bin/sh"
	if runtime.GOOS == "windows" {
		cfg.Shell = "powershell"
	}
	rf := &rootFlags{cfg: cfg}
	s := &session{cfg: cfg, engine: &captureEngine{}}
	resp := prompt.Response{Intent: prompt.IntentRunCommand, Steps: []string{"echo step-one", "echo step-two"}}
	var out strings.Builder
	if err := runCommandWithCorrection(context.Background(), s, rf, resp, &out, &out); err != nil {
		t.Fatalf("steps: %v", err)
	}
	text := out.String()
	i1 := strings.Index(text, "step-one")
	i2 := strings.Index(text, "step-two")
	if i1 < 0 || i2 < 0 || i1 > i2 {
		t.Fatalf("steps must run in order, got %q", text)
	}
	if !strings.Contains(text, "[step 1/2]") || !strings.Contains(text, "[step 2/2]") {
		t.Fatalf("step markers missing: %q", text)
	}
}

func TestEvaluatePolicyKeepsHarmlessLowRisk(t *testing.T) {
	resp := prompt.Response{
		Intent:  prompt.IntentRunCommand,
		Risk:    prompt.RiskLow,
		Command: "ls -la",
	}
	dec := evaluatePolicy(resp, &config.Config{})
	if !dec.Allowed || dec.Risk != prompt.RiskLow {
		t.Fatalf("ls -la should stay low and allowed: %+v", dec)
	}
}
