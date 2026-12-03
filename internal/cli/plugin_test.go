package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

func withPlugin(s *session) *session {
	s.plugins = map[string]tools.Plugin{
		"plugin_demo": {Name: "demo", Path: "dmsh-demo"},
	}
	s.registerOptionalTools()
	return s
}

func TestPluginToolSpecAndHelpMode(t *testing.T) {
	s := withPlugin(newToolSession(t, &captureEngine{}))

	found := false
	for _, spec := range s.toolSpecs() {
		if spec.Name == "plugin_demo" {
			found = true
		}
	}
	if !found {
		t.Fatal("an allowlisted plugin must be advertised to the model")
	}

	s.cfg.Mode = config.ModeHelp
	for _, spec := range s.toolSpecs() {
		if spec.Name == "plugin_demo" || spec.Name == tools.NameRunCommand {
			t.Fatalf("help mode must not advertise %q", spec.Name)
		}
	}
}

func TestPluginToolGates(t *testing.T) {
	ctx := context.Background()
	call := func(args string) llm.ToolCall {
		return llm.ToolCall{Name: "plugin_demo", Arguments: `{"args":"` + args + `"}`}
	}

	blocked := withPlugin(newToolSession(t, &captureEngine{}))
	blocked.cfg.DangerPatterns = []string{"forbidden"}
	res := decodeToolResult(t, blocked.runToolCall(ctx, call("forbidden"), io.Discard))
	if res.OK || !strings.Contains(res.Error, "blocked by security policy") {
		t.Fatalf("policy gate result = %+v", res)
	}

	dry := withPlugin(newToolSession(t, &captureEngine{}))
	dry.cfg.DryRun = true
	res = decodeToolResult(t, dry.runToolCall(ctx, call("safe"), io.Discard))
	if res.OK || !strings.Contains(res.Error, "dry-run") {
		t.Fatalf("dry-run gate result = %+v", res)
	}

	confirm := withPlugin(newToolSession(t, &captureEngine{}))
	res = decodeToolResult(t, confirm.runToolCall(ctx, call("safe"), io.Discard))
	if res.OK || !strings.Contains(res.Error, "confirmation is required") {
		t.Fatalf("confirmation gate result = %+v", res)
	}

	unknown := decodeToolResult(t, confirm.runToolCall(ctx, llm.ToolCall{
		Name: "plugin_unknown", Arguments: `{}`,
	}, io.Discard))
	if unknown.OK || !strings.Contains(unknown.Error, "not allowlisted") {
		t.Fatalf("unknown plugin result = %+v", unknown)
	}
}

// pluginsTuiWithNames builds a TUI model with typed plugins for the modal and
// slash-command tests.
func pluginsTuiWithNames(n int) tuiModel {
	m := newTestTui()
	m.width, m.height = 100, 30
	m.s.plugins = map[string]tools.Plugin{}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("demo%d", i)
		m.s.plugins[tools.PluginToolName(name)] = tools.Plugin{
			Name: name,
			Path: filepath.Join("bin", tools.PluginPrefix+name),
			Manifest: &tools.PluginManifest{
				SchemaVersion: 1,
				Name:          name,
				Description:   "demo helper",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{"path": map[string]any{"type": "string"}},
				},
				Capabilities: []string{tools.PluginCapabilityReadOnly},
			},
		}
	}
	return m
}

func TestPluginsMenuShowsManifestState(t *testing.T) {
	m := pluginsTuiWithNames(2).openPluginsMenu()
	box, ok := m.modal()
	if !ok || box.title != pluginsTitle {
		t.Fatalf("plugins modal not open: %+v", box)
	}
	joined := strings.Join(box.rows, "\n")
	if !strings.Contains(joined, "plugin_demo0") || !strings.Contains(joined, "manifest ok") {
		t.Fatalf("modal rows = %s", joined)
	}
	if !strings.Contains(joined, "read_only") {
		t.Fatalf("capabilities are not shown: %s", joined)
	}
}

func TestPluginsSlashOpensAndEscCloses(t *testing.T) {
	m := pluginsTuiWithNames(1)
	model, _ := m.handleSlash("/plugins")
	m = model.(tuiModel)
	if m.state != tuiPluginMenu {
		t.Fatalf("state = %v, want tuiPluginMenu", m.state)
	}
	m = press(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.state != tuiIdle {
		t.Fatalf("Esc must close the plugins window, state = %v", m.state)
	}
}

func TestPluginsMenuWarnsAboutInvalidManifest(t *testing.T) {
	m := pluginsTuiWithNames(1)
	p := m.s.plugins["plugin_demo0"]
	p.Manifest = nil
	p.ManifestErr = "schema_version must be 1"
	m.s.plugins["plugin_demo0"] = p
	box, _ := m.openPluginsMenu().modal()
	joined := strings.Join(box.rows, "\n")
	if !strings.Contains(joined, "manifest invalid") || !strings.Contains(joined, "schema_version") {
		t.Fatalf("invalid manifest is not explained: %s", joined)
	}
}

func TestPluginListCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AppData", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)

	bin := t.TempDir()
	exe := filepath.Join(bin, "dmsh-demo")
	if os.PathSeparator == '\\' {
		exe += ".exe"
	}
	if err := os.WriteFile(exe, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "schema_version": 1,
  "name": "demo",
  "parameters": {"type": "object", "properties": {"path": {"type": "string"}}},
  "capabilities": ["read_only"]
}`
	if err := os.WriteFile(filepath.Join(bin, "dmsh-demo.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	cfg := config.Default()
	cfg.PluginAllowlist = []string{"demo"}
	cmd := NewRootCmdWithConfig(cfg)
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"plugin", "list", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("plugin list: %v (%s)", err, errOut.String())
	}
	var payload struct {
		Plugins []struct {
			Name         string   `json:"name"`
			Tool         string   `json:"tool"`
			Capabilities []string `json:"capabilities"`
			Advertised   bool     `json:"advertised"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out.String())
	}
	if len(payload.Plugins) != 1 || payload.Plugins[0].Name != "demo" || !payload.Plugins[0].Advertised {
		t.Fatalf("unexpected plugins payload: %+v", payload.Plugins)
	}
	if payload.Plugins[0].Tool != "plugin_demo" || len(payload.Plugins[0].Capabilities) != 1 {
		t.Fatalf("unexpected plugin row: %+v", payload.Plugins[0])
	}
}
