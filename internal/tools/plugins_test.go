package tools

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/dedomorozoff/dmsh/internal/prompt"
)

func TestPluginToolName(t *testing.T) {
	cases := map[string]string{
		"git":       "plugin_git",
		"dmsh-git":  "plugin_git",
		" My-Tool ": "plugin_my-tool",
		"bad name":  "",
		"":          "",
	}
	for in, want := range cases {
		if got := PluginToolName(in); got != want {
			t.Errorf("PluginToolName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitArgs(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"one two", []string{"one", "two"}},
		{`a "b c" d`, []string{"a", "b c", "d"}},
		{"'a b' c", []string{"a b", "c"}},
		{`a\ b`, []string{"a b"}},
	}
	for _, tc := range cases {
		got, err := SplitArgs(tc.in)
		if err != nil {
			t.Fatalf("SplitArgs(%q): %v", tc.in, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("SplitArgs(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	if _, err := SplitArgs(`"unfinished`); err == nil {
		t.Fatal("an unterminated quote must be rejected")
	}
}

func TestDiscoverPluginsUsesAllowlist(t *testing.T) {
	dir := t.TempDir()
	name := "dmsh-demo"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dmsh-other.exe"), []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}

	found := DiscoverPlugins(dir, []string{"dmsh-demo", "other", "demo", "bad name"})
	names := make([]string, 0, len(found))
	for _, p := range found {
		names = append(names, p.Name)
	}
	want := []string{"demo", "other"}
	if runtime.GOOS != "windows" {
		want = []string{"demo"} // no .exe on Unix
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("plugins = %v, want %v", names, want)
	}
	if got := DiscoverPlugins(dir, nil); len(got) != 0 {
		t.Fatalf("an empty allowlist must expose nothing, got %v", got)
	}
}

func writePluginFixture(t *testing.T, dir, name, manifest string) {
	t.Helper()
	exe := name
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, exe), []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if manifest != "" {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

const demoManifest = `{
  "schema_version": 1,
  "name": "demo",
  "description": "Demo helper",
  "parameters": {
    "type": "object",
    "properties": {
      "action": {"type": "string", "enum": ["status", "log"]},
      "path": {"type": "string"},
      "short": {"type": "boolean"},
      "limit": {"type": "integer"},
      "tag": {"type": "array", "items": {"type": "string"}}
    },
    "required": ["action"]
  },
  "positional": ["action", "path"],
  "capabilities": ["read_only"]
}`

func TestPluginManifestBuildsTypedArgv(t *testing.T) {
	dir := t.TempDir()
	writePluginFixture(t, dir, "dmsh-demo", demoManifest)

	plugins := DiscoverPlugins(dir, []string{"demo"})
	if len(plugins) != 1 {
		t.Fatalf("plugins = %v", plugins)
	}
	p := plugins[0]
	if p.ManifestErr != "" {
		t.Fatalf("manifest error: %s", p.ManifestErr)
	}
	if p.Manifest == nil || !p.Advertised() {
		t.Fatalf("a valid manifest must be loaded and advertised: %+v", p)
	}
	if p.ManifestPath != filepath.Join(dir, "dmsh-demo.json") {
		t.Fatalf("manifest path = %q", p.ManifestPath)
	}

	spec := PluginSpecFor(p)
	if spec.Name != "plugin_demo" {
		t.Fatalf("spec name = %q", spec.Name)
	}
	if got := spec.Parameters["additionalProperties"]; got != false {
		t.Fatalf("additionalProperties = %v, want false", got)
	}
	if required, _ := spec.Parameters["required"].([]string); !reflect.DeepEqual(required, []string{"action"}) {
		t.Fatalf("required = %v", spec.Parameters["required"])
	}

	argv, err := PluginArgv(p, `{"action":"log","path":"repo with space","short":true,"limit":5,"tag":["a","b"]}`)
	if err != nil {
		t.Fatalf("PluginArgv: %v", err)
	}
	want := []string{"log", "repo with space", "--limit", "5", "--short", "--tag", "a", "--tag", "b"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv = %v, want %v", argv, want)
	}
}

func TestPluginManifestValidationRejectsBrokenSchemas(t *testing.T) {
	cases := map[string]string{
		"unknown field":      `{"schema_version":1,"name":"demo","parameters":{"type":"object","properties":{"x":{"type":"string"}}},"extra":true}`,
		"future schema":      `{"schema_version":2,"name":"demo","parameters":{"type":"object","properties":{"x":{"type":"string"}}}}`,
		"name mismatch":      `{"schema_version":1,"name":"other","parameters":{"type":"object","properties":{"x":{"type":"string"}}}}`,
		"no parameters":      `{"schema_version":1,"name":"demo"}`,
		"bad type":           `{"schema_version":1,"name":"demo","parameters":{"type":"object","properties":{"x":{"type":"file"}}}}`,
		"empty properties":   `{"schema_version":1,"name":"demo","parameters":{"type":"object","properties":{}}}`,
		"unknown required":   `{"schema_version":1,"name":"demo","parameters":{"type":"object","properties":{"x":{"type":"string"}},"required":["y"]}}`,
		"unknown capability": `{"schema_version":1,"name":"demo","parameters":{"type":"object","properties":{"x":{"type":"string"}}},"capabilities":["admin"]}`,
		"bad positional":     `{"schema_version":1,"name":"demo","parameters":{"type":"object","properties":{"x":{"type":"string"}}},"positional":["y"]}`,
	}
	for name, manifest := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writePluginFixture(t, dir, "dmsh-demo", manifest)
			plugins := DiscoverPlugins(dir, []string{"demo"})
			if len(plugins) != 1 {
				t.Fatalf("plugins = %v", plugins)
			}
			if plugins[0].ManifestErr == "" || plugins[0].Advertised() {
				t.Fatalf("a broken manifest must not be advertised: %+v", plugins[0])
			}
		})
	}
	if _, err := loadPluginManifest(filepath.Join(t.TempDir(), "missing.json"), "demo"); err != nil {
		t.Fatalf("missing sidecar = legacy plugin, got %v", err)
	}
}

func TestPluginArgvValidatesArguments(t *testing.T) {
	dir := t.TempDir()
	writePluginFixture(t, dir, "dmsh-demo", demoManifest)
	p := DiscoverPlugins(dir, []string{"demo"})[0]

	cases := map[string]string{
		"missing required": `{"path":"repo"}`,
		"unknown argument": `{"action":"status","verbose":true}`,
		"wrong type":       `{"action":"status","limit":"five"}`,
		"not an integer":   `{"action":"status","limit":1.5}`,
		"enum mismatch":    `{"action":"push"}`,
		"bad array item":   `{"action":"status","tag":[1]}`,
		"trailing data":    `{"action":"status"}{"x":1}`,
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := PluginArgv(p, args); err == nil {
				t.Fatalf("PluginArgv(%s) must fail", args)
			}
		})
	}
}

func TestPluginLegacyWithoutManifest(t *testing.T) {
	dir := t.TempDir()
	writePluginFixture(t, dir, "dmsh-demo", "")
	p := DiscoverPlugins(dir, []string{"demo"})[0]
	if p.Manifest != nil || p.ManifestErr != "" || !p.Advertised() {
		t.Fatalf("a plugin without a sidecar is legacy: %+v", p)
	}
	spec := PluginSpecFor(p)
	props, _ := spec.Parameters["properties"].(map[string]any)
	if _, ok := props["args"]; !ok {
		t.Fatalf("legacy schema has no args property: %v", spec.Parameters)
	}
	argv, err := PluginArgv(p, `{"args":"--flag value"}`)
	if err != nil {
		t.Fatalf("PluginArgv: %v", err)
	}
	if !reflect.DeepEqual(argv, []string{"--flag", "value"}) {
		t.Fatalf("argv = %v", argv)
	}
}

func TestPluginRiskCapabilityOnlyRaises(t *testing.T) {
	readOnly := Plugin{Name: "demo", Manifest: &PluginManifest{Capabilities: []string{PluginCapabilityReadOnly}}}
	if got := PluginRisk(readOnly); got != prompt.RiskMedium {
		t.Fatalf("read_only risk = %s, want medium", got)
	}
	mutating := Plugin{Name: "demo", Manifest: &PluginManifest{Capabilities: []string{PluginCapabilityMutating}}}
	if got := PluginRisk(mutating); got != prompt.RiskHigh {
		t.Fatalf("mutating risk = %s, want high", got)
	}
	legacy := Plugin{Name: "demo"}
	if got := PluginRisk(legacy); got != prompt.RiskMedium {
		t.Fatalf("legacy risk = %s, want medium", got)
	}
}
