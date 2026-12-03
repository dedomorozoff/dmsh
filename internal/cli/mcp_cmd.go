package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dedomorozoff/dmsh/internal/mcp"
	"github.com/spf13/cobra"
)

// newMCPCmd exposes MCP server inspection. Nothing is started without --probe:
// listing configuration must not spawn third-party processes.
func newMCPCmd(rf *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Inspect allowlisted Model Context Protocol servers",
	}
	cmd.AddCommand(newMCPListCmd(rf))
	return cmd
}

func newMCPListCmd(rf *rootFlags) *cobra.Command {
	var jsonOut, probe bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List configured MCP servers (--probe starts them and lists tools)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			allowed := make(map[string]bool, len(rf.cfg.MCPAllowlist))
			for _, name := range rf.cfg.MCPAllowlist {
				allowed[strings.TrimSpace(name)] = true
			}

			type row struct {
				Name    string   `json:"name"`
				Command string   `json:"command"`
				Args    []string `json:"args,omitempty"`
				Allowed bool     `json:"allowed"`
				Error   string   `json:"error,omitempty"`
				Tools   []string `json:"tools,omitempty"`
			}
			rows := make([]row, 0, len(rf.cfg.MCPServers))
			seen := make(map[string]bool, len(rf.cfg.MCPServers))
			for _, cfg := range rf.cfg.MCPServers {
				r := row{Name: cfg.Name, Command: cfg.Command, Args: cfg.Args, Allowed: allowed[cfg.Name]}
				switch {
				case strings.TrimSpace(cfg.Name) == "":
					r.Error = "empty name"
				case seen[cfg.Name]:
					r.Error = "duplicate name"
				case !r.Allowed:
					r.Error = "not in mcp_allowlist"
				default:
					if err := cfg.Validate(); err != nil {
						r.Error = err.Error()
					}
				}
				seen[cfg.Name] = true
				if probe && r.Error == "" {
					ctx, cancel := context.WithTimeout(cmd.Context(), 20*time.Second)
					client, err := mcp.Start(ctx, cfg, os.Stderr)
					if err != nil {
						r.Error = err.Error()
					} else {
						tools, err := client.Tools(ctx)
						if err != nil {
							r.Error = "tools/list: " + err.Error()
						}
						for _, tool := range tools {
							r.Tools = append(r.Tools, tool.Name)
						}
						_ = client.Close()
					}
					cancel()
				}
				rows = append(rows, r)
			}

			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]any{
					"ok":        true,
					"allowlist": rf.cfg.MCPAllowlist,
					"servers":   rows,
				})
			}

			out := cmd.OutOrStdout()
			if len(rf.cfg.MCPServers) == 0 {
				fmt.Fprintln(out, "mcp_servers is empty: MCP is disabled.")
				fmt.Fprintln(out, `Add {"name":"fs","command":"npx","args":["-y","@modelcontextprotocol/server-filesystem","."]} to mcp_servers and "fs" to mcp_allowlist.`)
				return nil
			}
			w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tALLOWED\tSTATUS\tCOMMAND")
			for _, r := range rows {
				status := "ok"
				if r.Error != "" {
					status = "error: " + r.Error
				} else if probe {
					status = fmt.Sprintf("%d tools", len(r.Tools))
				}
				fmt.Fprintf(w, "%s\t%v\t%s\t%s\n", r.Name, r.Allowed, status, r.Command)
			}
			_ = w.Flush()
			if probe {
				for _, r := range rows {
					if len(r.Tools) == 0 {
						continue
					}
					fmt.Fprintf(out, "\n%s:\n", r.Name)
					for _, tool := range r.Tools {
						fmt.Fprintf(out, "  %s\n", tool)
					}
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print the result as JSON")
	cmd.Flags().BoolVar(&probe, "probe", false, "start every allowlisted server and list its tools")
	return cmd
}
