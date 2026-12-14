package mcp

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/AmrSaber/mcp-gateway/internal/proxy"
)

// CallArgs are the inputs to mcp_call.
type CallArgs struct {
	Server string         `json:"server" jsonschema:"the server the tool belongs to (from mcp_search results)."`
	Tool   string         `json:"tool" jsonschema:"the tool name to invoke (from mcp_search results)."`
	Args   map[string]any `json:"args,omitempty" jsonschema:"arguments to pass to the tool, matching its input schema (see mcp_describe)."`
}

func callTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "mcp_call",
		Description: "Invoke a tool on one of the MCP servers fronted by the gateway, identified by server and name " +
			"(as returned by mcp_search). Pass the tool's arguments in 'args' " +
			"(see mcp_describe for its schema). Returns the tool's result verbatim.",
	}
}

func callHandler(manager *proxy.Manager) func(context.Context, *mcp.CallToolRequest, CallArgs) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, args CallArgs) (*mcp.CallToolResult, any, error) {
		// Input responses and state belong to the downstream's own multi round-trip
		// exchange (for example an elicitation answered by the host): pass them on.
		result, err := manager.Call(ctx, args.Server, &mcp.CallToolParams{
			Name:           args.Tool,
			Arguments:      args.Args,
			InputResponses: req.Params.InputResponses,
			RequestState:   req.Params.RequestState,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("calling tool: %w", err)
		}

		return result, nil, nil
	}
}
