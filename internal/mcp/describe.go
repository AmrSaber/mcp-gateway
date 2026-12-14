package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/AmrSaber/mcp-gateway/internal/proxy"
)

// DescribeArgs are the inputs to mcp_describe.
type DescribeArgs struct {
	Server string `json:"server" jsonschema:"the server the item belongs to (from mcp_search results)."`
	Kind   string `json:"kind" jsonschema:"the kind of item to describe: tool, resource, template or prompt (from mcp_search results). Required, because different kinds can share a name."`
	Name   string `json:"name" jsonschema:"the item's name as returned by mcp_search: tool or prompt name, resource URI, or resource URI template."`
}

func describeTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "mcp_describe",
		Description: "Get the full definition of one item fronted by the gateway, identified by its server, kind and name " +
			"(all as returned by mcp_search). For a tool it returns the input schema (use before mcp_call); " +
			"for a prompt, its arguments (use before mcp_prompt); for a resource or template, its details " +
			"such as MIME type and description (use before mcp_read).",
	}
}

func describeHandler(manager *proxy.Manager) func(context.Context, *mcp.CallToolRequest, DescribeArgs) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, args DescribeArgs) (*mcp.CallToolResult, any, error) {
		kind, err := proxy.ParseKind(args.Kind)
		if err != nil {
			return nil, nil, err
		}

		def, err := manager.Describe(ctx, args.Server, kind, args.Name)
		if err != nil {
			return nil, nil, fmt.Errorf("describing %s: %w", kind, err)
		}

		out, err := json.Marshal(def)
		if err != nil {
			return nil, nil, fmt.Errorf("marshalling definition: %w", err)
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(out)}},
		}, nil, nil
	}
}
