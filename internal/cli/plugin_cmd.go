package cli

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/dedomorozoff/dmsh/internal/tools"
	"github.com/spf13/cobra"
)

// newPluginCmd exposes read-only plugin inspection. Plugins are still enabled
// through plugin_allowlist: discovery never executes a helper.
func newPluginCmd(rf *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plugin",
		Short: "Inspect allowlisted dmsh-* plugins",
	}
	cmd.AddCommand(newPluginListCmd(rf))
	return cmd
}

func newPluginListCmd(rf *rootFlags) *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List discovered plugins, their manifests and capabilities",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			plugins := tools.DiscoverPlugins(os.Getenv("PATH"), rf.cfg.PluginAllowlist)
			if jsonOut {
				rows := make([]map[string]any, 0, len(plugins))
				for _, p := range plugins {
					rows = append(rows, map[string]any{
						"name":         p.Name,
						"tool":         tools.PluginToolName(p.Name),
						"path":         p.Path,
						"manifest":     p.ManifestPath,
						"capabilities": p.Capabilities(),
						"error":        p.ManifestErr,
						"advertised":   p.Advertised(),
					})
				}
				return writeJSON(cmd.OutOrStdout(), map[string]any{
					"ok":        true,
					"allowlist": rf.cfg.PluginAllowlist,
					"plugins":   rows,
				})
			}

			out := cmd.OutOrStdout()
			if len(rf.cfg.PluginAllowlist) == 0 {
				fmt.Fprintln(out, "plugin_allowlist is empty: no plugins are enabled.")
				fmt.Fprintln(out, `Add names to plugin_allowlist; a helper dmsh-<name> in PATH becomes the tool plugin_<name>.`)
				return nil
			}
			if len(plugins) == 0 {
				fmt.Fprintf(out, "No allowlisted helpers found in PATH (allowlist: %s).\n", strings.Join(rf.cfg.PluginAllowlist, ", "))
				return nil
			}

			w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tTOOL\tMANIFEST\tCAPABILITIES\tSTATUS\tPATH")
			for _, p := range plugins {
				manifest := p.ManifestPath
				if manifest == "" {
					manifest = "-"
				}
				caps := "-"
				if c := p.Capabilities(); len(c) > 0 {
					caps = strings.Join(c, ",")
				}
				status := "legacy"
				switch {
				case p.ManifestErr != "":
					status = "invalid: " + p.ManifestErr
				case p.Manifest != nil:
					status = "ok"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
					p.Name, tools.PluginToolName(p.Name), manifest, caps, status, p.Path)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print plugins as JSON")
	return cmd
}
