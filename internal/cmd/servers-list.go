package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/AmrSaber/mcp-gateway/internal/proxy"
)

func newServersListCmd() *cobra.Command {
	var output string

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the fronted servers and their descriptions",
		Long: "List the MCP servers fronted by the gateway and their descriptions.\n\n" +
			"Default output is YAML for readability. Use -o json for the machine-readable\n" +
			"form the opencode plugin parses to inject the server list into the agent.",
		RunE: func(_ *cobra.Command, _ []string) error {
			if output != "yaml" && output != "json" {
				return fmt.Errorf("invalid output format %q: expected yaml or json", output)
			}

			config, err := proxy.LoadConfig()
			if err != nil {
				return fmt.Errorf("loading config: %w", err)
			}

			manager := proxy.NewManager(config)
			// Without a cache dir the list is simply shown without instructions.
			if cache, err := proxy.NewInstructionsCache(); err == nil {
				manager.SetInstructionsCache(cache)
			}
			servers := manager.Servers()

			var rendered []byte
			if output == "json" {
				// Stable, non-nil array so the plugin always gets valid JSON.
				if servers == nil {
					servers = []proxy.ServerInfo{}
				}
				rendered, err = json.Marshal(servers)
			} else {
				rendered, err = yaml.Marshal(servers)
			}
			if err != nil {
				return fmt.Errorf("rendering servers: %w", err)
			}

			fmt.Print(string(rendered))
			if output == "json" {
				fmt.Println()
			}
			return nil
		},
	}

	cmd.Flags().StringVarP(&output, "output", "o", "yaml", "Output format: yaml or json")

	return cmd
}
