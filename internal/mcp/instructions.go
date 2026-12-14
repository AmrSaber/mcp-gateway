package mcp

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/AmrSaber/mcp-gateway/internal/proxy"
)

// InstructionsArgs are the inputs to mcp_instructions.
type InstructionsArgs struct {
	Server string `json:"server" jsonschema:"the server to get instructions for (a name from the server list)."`
}

func instructionsTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "mcp_instructions",
		Description: "Get the usage instructions of a fronted MCP server. " +
			"Call this once for a server before you first use it (before mcp_search with that server, or mcp_call), " +
			"because the instructions can change how its tools must be used. " +
			"Fetching them connects the server if it isn't connected yet.",
	}
}

func instructionsHandler(manager *proxy.Manager) func(context.Context, *mcp.CallToolRequest, InstructionsArgs) (*mcp.CallToolResult, any, error) {
	return func(_ context.Context, _ *mcp.CallToolRequest, args InstructionsArgs) (*mcp.CallToolResult, any, error) {
		instructions, err := manager.Instructions(args.Server)
		if err != nil {
			return nil, nil, fmt.Errorf("getting instructions: %w", err)
		}
		if instructions == "" {
			instructions = fmt.Sprintf("Server %q has no special instructions.", args.Server)
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: instructions}},
		}, nil, nil
	}
}
