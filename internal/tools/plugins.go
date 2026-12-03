package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/prompt"
)

// PluginPrefix is the naming convention for external dmsh helpers in PATH.
const PluginPrefix = "dmsh-"

// Capabilities a plugin manifest may declare. They can only raise the risk of
// a call: a plugin without a manifest is always treated as medium risk.
const (
	PluginCapabilityReadOnly = "read_only"
	PluginCapabilityNetwork  = "network"
	PluginCapabilityMutating = "mutating"
)

// Plugin — discovered, allowlisted executable exposed to the model.
type Plugin struct {
	Name string // suffix, e.g. "git"
	Path string // absolute path to dmsh-git

	// Manifest is loaded from the dmsh-<name>.json sidecar next to the
	// executable. Nil means either a legacy plugin (plain "args" string) or a
	// manifest that failed validation; ManifestErr tells the two apart.
	Manifest     *PluginManifest
	ManifestPath string
	ManifestErr  string
}

// PluginManifest is the optional typed description of a plugin. The model sees
// Parameters as the tool schema and PluginArgv turns its arguments into argv
// without a shell.
type PluginManifest struct {
	SchemaVersion int            `json:"schema_version"`
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Parameters    map[string]any `json:"parameters"`
	Positional    []string       `json:"positional,omitempty"`
	Capabilities  []string       `json:"capabilities,omitempty"`
}

// Capabilities returns the declared capabilities in a stable order.
func (p Plugin) Capabilities() []string {
	if p.Manifest == nil {
		return nil
	}
	return append([]string(nil), p.Manifest.Capabilities...)
}

// Advertised reports whether the plugin can be shown to the model. A plugin
// with a broken manifest is discovered (so /plugins can explain it) but not
// advertised: silently falling back to raw args would hide the typo.
func (p Plugin) Advertised() bool {
	return p.Name != "" && p.Path != "" && p.ManifestErr == ""
}

// PluginToolName converts a plugin suffix into a tool name. Only simple names
// become tools: the model sees a short, predictable identifier.
func PluginToolName(name string) string {
	name = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(name, PluginPrefix)))
	if name == "" {
		return ""
	}
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			continue
		}
		return ""
	}
	return "plugin_" + name
}

// DiscoverPlugins resolves allowlisted names against PATH and loads their
// manifests. Nothing is executed during discovery: an empty allowlist means
// the feature is off.
func DiscoverPlugins(pathList string, allowlist []string) []Plugin {
	var out []Plugin
	seen := map[string]bool{}
	for _, raw := range allowlist {
		name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(raw, PluginPrefix)))
		if name == "" || seen[name] || PluginToolName(name) == "" {
			continue
		}
		seen[name] = true
		path := findPlugin(pathList, name)
		if path == "" {
			continue
		}
		plugin := Plugin{Name: name, Path: path}
		manifestPath := manifestSidecar(path)
		manifest, err := loadPluginManifest(manifestPath, name)
		switch {
		case err != nil:
			plugin.ManifestPath = manifestPath
			plugin.ManifestErr = err.Error()
		case manifest != nil:
			plugin.Manifest = manifest
			plugin.ManifestPath = manifestPath
		}
		out = append(out, plugin)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// manifestSidecar is the manifest path for an executable: dmsh-git.exe (or
// dmsh-git) is described by dmsh-git.json in the same directory.
func manifestSidecar(executable string) string {
	base := filepath.Base(executable)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	return filepath.Join(filepath.Dir(executable), base+".json")
}

func findPlugin(pathList, name string) string {
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" {
			continue
		}
		base := PluginPrefix + name
		candidates := []string{filepath.Join(dir, base)}
		if runtime.GOOS == "windows" {
			candidates = append(candidates, filepath.Join(dir, base+".exe"))
		}
		for _, path := range candidates {
			info, err := os.Stat(path)
			if err != nil || info.IsDir() || !info.Mode().IsRegular() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
				continue
			}
			return path
		}
	}
	return ""
}

// loadPluginManifest reads a sidecar. A missing file is not an error: it is a
// legacy plugin. Everything else must validate strictly so a typo cannot
// silently change the tool schema.
func loadPluginManifest(path, pluginName string) (*PluginManifest, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	var m PluginManifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("invalid manifest JSON: %w", err)
	}
	if err := m.validate(pluginName); err != nil {
		return nil, err
	}
	return &m, nil
}

func (m *PluginManifest) validate(pluginName string) error {
	if m.SchemaVersion != 1 {
		return fmt.Errorf("schema_version must be 1, got %d", m.SchemaVersion)
	}
	name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(m.Name, PluginPrefix)))
	if name != strings.ToLower(strings.TrimSpace(pluginName)) {
		return fmt.Errorf("manifest name %q does not match plugin %q", m.Name, pluginName)
	}
	props, _, err := manifestSchemaParts(m.Parameters)
	if err != nil {
		return err
	}
	if len(m.Positional) > len(props) {
		return errors.New("positional lists more arguments than the schema declares")
	}
	seenPositional := map[string]bool{}
	for _, name := range m.Positional {
		propAny, ok := props[name]
		if !ok {
			return fmt.Errorf("positional argument %q is not declared in parameters", name)
		}
		if seenPositional[name] {
			return fmt.Errorf("positional argument %q is listed twice", name)
		}
		seenPositional[name] = true
		prop, _ := propAny.(map[string]any)
		if typ, _ := prop["type"].(string); typ == "boolean" {
			return fmt.Errorf("positional argument %q cannot be boolean", name)
		}
	}
	for _, cap := range m.Capabilities {
		switch cap {
		case PluginCapabilityReadOnly, PluginCapabilityNetwork, PluginCapabilityMutating:
		default:
			return fmt.Errorf("unknown capability %q (expected read_only, network or mutating)", cap)
		}
	}
	return nil
}

// manifestSchemaParts validates a JSON-schema object of scalar/array
// properties and returns its properties and required names.
func manifestSchemaParts(parameters map[string]any) (map[string]any, []string, error) {
	if parameters == nil {
		return nil, nil, errors.New("parameters is required")
	}
	if typ, _ := parameters["type"].(string); typ != "object" {
		return nil, nil, errors.New(`parameters.type must be "object"`)
	}
	rawProps, ok := parameters["properties"].(map[string]any)
	if !ok || len(rawProps) == 0 {
		return nil, nil, errors.New("parameters.properties must be a non-empty object")
	}
	props := make(map[string]any, len(rawProps))
	for name, raw := range rawProps {
		prop, ok := raw.(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("property %q must be an object", name)
		}
		typ, _ := prop["type"].(string)
		switch typ {
		case "string", "integer", "number", "boolean":
		case "array":
			items, ok := prop["items"].(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("array property %q needs an items schema", name)
			}
			itemType, _ := items["type"].(string)
			if itemType != "string" && itemType != "integer" && itemType != "number" && itemType != "boolean" {
				return nil, nil, fmt.Errorf("array property %q has an unsupported item type", name)
			}
		default:
			return nil, nil, fmt.Errorf("property %q has unsupported type %q", name, typ)
		}
		props[name] = prop
	}
	required, err := stringList(parameters["required"])
	if err != nil {
		return nil, nil, fmt.Errorf("parameters.required: %w", err)
	}
	for _, name := range required {
		if _, ok := props[name]; !ok {
			return nil, nil, fmt.Errorf("required argument %q is not declared in properties", name)
		}
	}
	return props, required, nil
}

func stringList(v any) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	raw, ok := v.([]any)
	if !ok {
		return nil, errors.New("must be an array of strings")
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil, errors.New("must be an array of strings")
		}
		out = append(out, s)
	}
	return out, nil
}

// PluginArgs — аргументы legacy-инструмента плагина без манифеста.
type PluginArgs struct {
	Args string `json:"args,omitempty"`
}

// PluginSpec describes one external tool in the legacy, untyped form: the
// model gets only a plain string of arguments.
func PluginSpec(name string) llm.ToolSpec {
	return llm.ToolSpec{
		Name:        PluginToolName(name),
		Description: "Run the allowlisted external helper " + PluginPrefix + name + " with the given arguments.",
		Parameters: objectSchema(map[string]any{
			"args": map[string]any{
				"type":        "string",
				"description": "Space-separated arguments for the helper (quotes group words).",
			},
		}, "args"),
	}
}

// PluginSpecFor returns the schema for a plugin: the manifest schema when one
// is present, the legacy "args" string otherwise.
func PluginSpecFor(p Plugin) llm.ToolSpec {
	if p.Manifest == nil {
		return PluginSpec(p.Name)
	}
	desc := strings.TrimSpace(p.Manifest.Description)
	if desc == "" {
		desc = "Run the allowlisted external helper " + PluginPrefix + p.Name + "."
	}
	if caps := p.Capabilities(); len(caps) > 0 {
		desc += " Capabilities: " + strings.Join(caps, ", ") + "."
	}
	props, required, _ := manifestSchemaParts(p.Manifest.Parameters)
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return llm.ToolSpec{Name: PluginToolName(p.Name), Description: desc, Parameters: schema}
}

// PluginRisk is the minimum risk of a plugin call. A manifest can only raise
// it: read_only still needs confirmation, network/mutating are high risk.
func PluginRisk(p Plugin) prompt.Risk {
	for _, cap := range p.Capabilities() {
		if cap == PluginCapabilityNetwork || cap == PluginCapabilityMutating {
			return prompt.RiskHigh
		}
	}
	return prompt.RiskMedium
}

// PluginArgv turns a tool call into argv. Legacy plugins still take one string
// split by SplitArgs; typed plugins are validated against the manifest and
// mapped to --flags (or bare words for positional fields). No shell is
// involved, so metacharacters stay literal.
func PluginArgv(p Plugin, raw string) ([]string, error) {
	if p.Manifest == nil {
		var args PluginArgs
		if err := decodeToolArgs(raw, &args); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
		return SplitArgs(args.Args)
	}

	values, err := decodeArgMap(raw)
	if err != nil {
		return nil, err
	}
	props, required, err := manifestSchemaParts(p.Manifest.Parameters)
	if err != nil {
		return nil, err
	}
	for _, name := range required {
		if _, ok := values[name]; !ok {
			return nil, fmt.Errorf("missing required argument %q", name)
		}
	}
	for name, v := range values {
		propAny, ok := props[name]
		if !ok {
			return nil, fmt.Errorf("unknown argument %q", name)
		}
		prop, _ := propAny.(map[string]any)
		if err := checkArgValue(name, prop, v); err != nil {
			return nil, err
		}
	}

	var argv []string
	used := map[string]bool{}
	for _, name := range p.Manifest.Positional {
		v, ok := values[name]
		if !ok {
			continue
		}
		argv = append(argv, formatArg(v))
		used[name] = true
	}
	flags := make([]string, 0, len(values))
	for name := range values {
		if !used[name] {
			flags = append(flags, name)
		}
	}
	sort.Strings(flags)
	for _, name := range flags {
		switch v := values[name].(type) {
		case bool:
			if v {
				argv = append(argv, "--"+flagName(name))
			}
		case []any:
			for _, item := range v {
				argv = append(argv, "--"+flagName(name), formatArg(item))
			}
		default:
			argv = append(argv, "--"+flagName(name), formatArg(v))
		}
	}
	return argv, nil
}

func decodeToolArgs(raw string, v any) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "{}"
	}
	return json.Unmarshal([]byte(raw), v)
}

func decodeArgMap(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "{}"
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var values map[string]any
	if err := dec.Decode(&values); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if dec.More() {
		return nil, errors.New("invalid arguments: trailing data")
	}
	if values == nil {
		values = map[string]any{}
	}
	return values, nil
}

func checkArgValue(name string, schema map[string]any, v any) error {
	typ, _ := schema["type"].(string)
	switch typ {
	case "string":
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("argument %q must be a string", name)
		}
		if enum := schemaEnum(schema); len(enum) > 0 && !containsString(enum, s) {
			return fmt.Errorf("argument %q must be one of %s", name, strings.Join(enum, ", "))
		}
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return fmt.Errorf("argument %q must be an integer", name)
		}
		if _, err := n.Int64(); err != nil {
			return fmt.Errorf("argument %q must be an integer", name)
		}
	case "number":
		n, ok := v.(json.Number)
		if !ok {
			return fmt.Errorf("argument %q must be a number", name)
		}
		if _, err := n.Float64(); err != nil {
			return fmt.Errorf("argument %q must be a number", name)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("argument %q must be a boolean", name)
		}
	case "array":
		list, ok := v.([]any)
		if !ok {
			return fmt.Errorf("argument %q must be an array", name)
		}
		items, _ := schema["items"].(map[string]any)
		for i, item := range list {
			if err := checkArgValue(fmt.Sprintf("%s[%d]", name, i), items, item); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("argument %q has an unsupported schema type", name)
	}
	return nil
}

func schemaEnum(schema map[string]any) []string {
	raw, ok := schema["enum"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func containsString(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

func formatArg(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case json.Number:
		return val.String()
	case bool:
		return strconv.FormatBool(val)
	default:
		return fmt.Sprint(val)
	}
}

func flagName(name string) string {
	return strings.ReplaceAll(name, "_", "-")
}

// SplitArgs splits plugin arguments without a shell. Quotes group words, so a
// path with spaces stays a single argv entry and metacharacters stay literal.
func SplitArgs(raw string) ([]string, error) {
	var args []string
	var cur strings.Builder
	var quote rune
	escaped, started := false, false
	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			escaped, started = false, true
			continue
		}
		switch {
		case quote != 0:
			switch r {
			case quote:
				quote = 0
			case '\\':
				escaped = true
			default:
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, started = r, true
		case r == '\\':
			escaped, started = true, true
		case r == ' ' || r == '\t' || r == '\n':
			if started {
				args = append(args, cur.String())
				cur.Reset()
				started = false
			}
		default:
			cur.WriteRune(r)
			started = true
		}
	}
	if escaped {
		cur.WriteRune('\\')
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated %c quote", quote)
	}
	if started {
		args = append(args, cur.String())
	}
	return args, nil
}
