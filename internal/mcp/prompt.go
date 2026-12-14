package mcp

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/AmrSaber/mcp-gateway/internal/proxy"
)

// PromptArgs are the inputs to mcp_prompt.
type PromptArgs struct {
	Server string            `json:"server" jsonschema:"the server the prompt belongs to (from mcp_search results)."`
	Name   string            `json:"name" jsonschema:"the prompt name to render (from mcp_search results)."`
	Args   map[string]string `json:"args,omitempty" jsonschema:"string arguments for the prompt (see mcp_describe with kind prompt)."`
}

func promptTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "mcp_prompt",
		Description: "Render a prompt from one of the MCP servers fronted by the gateway, identified by server and name " +
			"(as returned by mcp_search). Pass its arguments in 'args' (see mcp_describe with kind prompt). " +
			"Returns the prompt's messages, each labelled with its role.",
	}
}

func promptHandler(manager *proxy.Manager) func(context.Context, *mcp.CallToolRequest, PromptArgs) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, args PromptArgs) (*mcp.CallToolResult, any, error) {
		result, err := manager.GetPrompt(ctx, args.Server, args.Name, args.Args)
		if err != nil {
			return nil, nil, fmt.Errorf("getting prompt: %w", err)
		}

		// A tool result has no roles, so label each message with its own.
		out := &mcp.CallToolResult{}
		for _, message := range result.Messages {
			out.Content = append(out.Content, &mcp.TextContent{Text: fmt.Sprintf("[%s]", message.Role)}, message.Content)
		}

		return out, nil, nil
	}
}
