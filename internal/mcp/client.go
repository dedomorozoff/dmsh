// Package mcp is a minimal Model Context Protocol client over stdio: it
// starts a server, performs the initialize handshake and exposes tools/list
// and tools/call. Only stdio is supported: HTTP transports and OAuth stay out
// until there is a reason to trust them.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dedomorozoff/dmsh/internal/executor"
)

// ProtocolVersion is the MCP revision dmsh speaks. A server may answer with
// another version; only the transport and the two methods above are used.
const ProtocolVersion = "2024-11-05"

const (
	// DefaultTimeout bounds one request. A hung server must not freeze the
	// TUI, so every call carries it.
	DefaultTimeout = 15 * time.Second
	maxLineBytes   = 4 << 20
	maxTools       = 200
	maxPages       = 5
	// MaxResultBytes caps the text returned to the model: a server can print
	// megabytes, and the model context is the scarce resource.
	MaxResultBytes = 256 << 10
)

// ServerConfig is one configured server. Env holds KEY=VALUE pairs: secrets
// come from the environment, never from the config's own fields, so they do
// not reach logs and audit.
type ServerConfig struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	Env     []string `json:"env,omitempty"`
}

var serverNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// Validate rejects a server that cannot be named safely or started at all.
func (c ServerConfig) Validate() error {
	if !serverNameRe.MatchString(c.Name) {
		return fmt.Errorf("mcp server name %q must match [a-z0-9][a-z0-9_-]{0,31}", c.Name)
	}
	if strings.TrimSpace(c.Command) == "" {
		return fmt.Errorf("mcp server %q has no command", c.Name)
	}
	for _, kv := range c.Env {
		if !strings.Contains(kv, "=") {
			return fmt.Errorf("mcp server %q env entry %q is not KEY=VALUE", c.Name, kv)
		}
	}
	return nil
}

// Tool is one entry of tools/list. ReadOnly and Destructive come from the
// server's annotations and can only raise the risk, never lower it.
type Tool struct {
	Name        string
	Description string
	Parameters  map[string]any
	ReadOnly    bool
	Destructive bool
}

type rawTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations struct {
		ReadOnlyHint    bool `json:"readOnlyHint"`
		DestructiveHint bool `json:"destructiveHint"`
	} `json:"annotations"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Client is a running stdio server. Requests are serialized: the protocol
// allows concurrency, but dmsh calls one tool at a time and a single
// outstanding id keeps the reader simple.
type Client struct {
	name    string
	cfg     ServerConfig
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	lines   chan []byte
	done    chan struct{}
	timeout time.Duration

	mu      sync.Mutex
	nextID  int
	closed  bool
	waitErr error
}

// Start launches the server and performs the initialize handshake. logw
// receives the server's stderr; nil discards it.
func Start(ctx context.Context, cfg ServerConfig, logw io.Writer) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if logw == nil {
		logw = io.Discard
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Env = append(os.Environ(), cfg.Env...)
	cmd.Stderr = logw
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp %s: stdin: %w", cfg.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp %s: stdout: %w", cfg.Name, err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("mcp %s: start %s: %w", cfg.Name, cfg.Command, err)
	}

	c := &Client{
		name:    cfg.Name,
		cfg:     cfg,
		cmd:     cmd,
		stdin:   stdin,
		lines:   make(chan []byte, 16),
		done:    make(chan struct{}),
		timeout: DefaultTimeout,
	}
	go c.read(stdout)
	go c.wait()

	initCtx, cancel := context.WithTimeout(ctx, 2*DefaultTimeout)
	defer cancel()
	var res struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	params := map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "dmsh", "version": "dev"},
	}
	if err := c.request(initCtx, "initialize", params, &res); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("mcp %s: initialize: %w", cfg.Name, err)
	}
	if err := c.notify("notifications/initialized", nil); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("mcp %s: initialized: %w", cfg.Name, err)
	}
	return c, nil
}

// Name returns the configured server name.
func (c *Client) Name() string { return c.name }

// read pumps newline-delimited JSON messages into c.lines.
func (c *Client) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxLineBytes)
	for sc.Scan() {
		line := make([]byte, len(sc.Bytes()))
		copy(line, sc.Bytes())
		select {
		case c.lines <- line:
		case <-c.done:
			return
		}
	}
	close(c.lines)
}

// wait reaps the process; Close relies on it and never blocks on a live child.
func (c *Client) wait() {
	c.waitErr = c.cmd.Wait()
	close(c.done)
}

func (c *Client) notify(method string, params any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	return c.write(msg)
}

func (c *Client) write(msg map[string]any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if _, err := c.stdin.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

// request sends one call and waits for the matching response. Server
// notifications and stale ids are skipped.
func (c *Client) request(ctx context.Context, method string, params any, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("client is closed")
	}
	c.nextID++
	id := c.nextID
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if err := c.write(msg); err != nil {
		return err
	}

	timer := time.NewTimer(c.timeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("%s timed out after %s", method, c.timeout)
		case <-c.done:
			return fmt.Errorf("server exited: %v", c.waitErr)
		case line, ok := <-c.lines:
			if !ok {
				return errors.New("server closed stdout")
			}
			var resp struct {
				ID     *int            `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *rpcError       `json:"error"`
			}
			if err := json.Unmarshal(line, &resp); err != nil {
				continue
			}
			if resp.ID == nil || *resp.ID != id {
				continue
			}
			if resp.Error != nil {
				return fmt.Errorf("%s: %s (code %d)", method, resp.Error.Message, resp.Error.Code)
			}
			if out == nil {
				return nil
			}
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("%s: bad result: %w", method, err)
			}
			return nil
		}
	}
}

// Tools lists the server's tools, following pagination up to a bound.
func (c *Client) Tools(ctx context.Context) ([]Tool, error) {
	var tools []Tool
	cursor := ""
	seen := make(map[string]bool)
	for page := 0; page < maxPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res struct {
			Tools      []rawTool `json:"tools"`
			NextCursor string    `json:"nextCursor"`
		}
		if err := c.request(ctx, "tools/list", params, &res); err != nil {
			return nil, err
		}
		for _, t := range res.Tools {
			name := strings.TrimSpace(t.Name)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			tools = append(tools, Tool{
				Name:        name,
				Description: strings.TrimSpace(t.Description),
				Parameters:  t.InputSchema,
				ReadOnly:    t.Annotations.ReadOnlyHint,
				Destructive: t.Annotations.DestructiveHint,
			})
			if len(tools) >= maxTools {
				return tools, nil
			}
		}
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return tools, nil
}

// Call invokes one tool and flattens its text content. The bool reports the
// server's isError flag: a tool-level failure, not a transport failure.
func (c *Client) Call(ctx context.Context, name string, args json.RawMessage) (string, bool, error) {
	params := map[string]any{"name": name}
	if len(args) > 0 {
		params["arguments"] = args
	} else {
		params["arguments"] = map[string]any{}
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := c.request(ctx, "tools/call", params, &res); err != nil {
		return "", false, err
	}
	var b strings.Builder
	for _, part := range res.Content {
		if part.Type == "" || part.Type == "text" {
			b.WriteString(part.Text)
		}
	}
	text := b.String()
	if len(text) > MaxResultBytes {
		text = text[:MaxResultBytes] + "\n[truncated]"
	}
	return text, res.IsError, nil
}

// Close shuts the server down: stdin first (a polite exit), then the process
// tree. It is safe to call more than once.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	stdin := c.stdin
	c.mu.Unlock()

	_ = stdin.Close()
	select {
	case <-c.done:
		return nil
	case <-time.After(2 * time.Second):
	}
	if err := executor.Stop(c.cmd); err != nil {
		return fmt.Errorf("stop mcp %s: %w", c.name, err)
	}
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
		return fmt.Errorf("mcp %s did not exit", c.name)
	}
	return nil
}
