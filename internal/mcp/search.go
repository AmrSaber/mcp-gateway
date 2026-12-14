package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/AmrSaber/mcp-gateway/internal/proxy"
)

// SearchArgs are the inputs to mcp_search.
type SearchArgs struct {
	Query  []string `json:"query" jsonschema:"one or more search keywords (required, non-empty); an item matches if its name, description, or input schema contains ANY term (case-insensitive). Pass individual keywords rather than a full sentence, e.g. [\"event\", \"meeting\", \"calendar\"]."`
	Server string   `json:"server,omitempty" jsonschema:"optional: restrict results to this server."`
	Kind   string   `json:"kind,omitempty" jsonschema:"optional: restrict results to one kind: tool, resource, template or prompt. Defaults to all kinds."`
	Limit  int      `json:"limit,omitempty" jsonschema:"optional: max results to return. Defaults to 15; may be raised up to 50. Values above 50 are rejected."`
}

func searchTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "mcp_search",
		Description: "Search for tools, resources, resource templates and prompts provided by the MCP servers " +
			"fronted by the gateway. Their definitions are kept out of your context to save tokens — use this to discover them. " +
			"Pass 'query' as a non-empty list of keywords (not a full sentence); an item matches if any term " +
			"appears in its name, description, or input schema. Set 'kind' to search only one kind. " +
			"Results are ranked by how many of your keywords match (broadest coverage first), then by where " +
			"they matched (name > description > schema), and capped at 15 by default (raise 'limit' up to 50). " +
			"Each result is {server, kind, name, title?, description, matched, matchedFields}: 'kind' is one of " +
			"tool | resource | template | prompt, and 'name' is the identifier to pass on (tool or prompt name, " +
			"resource URI, or resource URI template). 'matched' is which of your keywords hit, 'matchedFields' is " +
			"where they hit. " +
			"NOTE: schemas are NOT returned here. If 'matchedFields' includes \"input schema\" (or you " +
			"need a tool's parameters or a prompt's arguments), call mcp_describe next with the result's kind — " +
			"mega-tools often bury their real capabilities (routes, options) in parameter descriptions. " +
			"Then act: mcp_call runs a tool. Read a resource with your own MCP resource tools, using the result's 'uri' " +
			"(for a template, fill in its placeholders first). A prompt of a connected server is offered natively by the " +
			"gateway as '<server>__<name>'.",
	}
}

func searchHandler(manager *proxy.Manager) func(context.Context, *mcp.CallToolRequest, SearchArgs) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, args SearchArgs) (*mcp.CallToolResult, any, error) {
		hits, err := manager.Search(ctx, args.Query, args.Server, args.Kind, args.Limit)
		if err != nil {
			return nil, nil, fmt.Errorf("searching: %w", err)
		}

		out, err := json.Marshal(hits)
		if err != nil {
			return nil, nil, fmt.Errorf("marshalling results: %w", err)
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(out)}},
		}, nil, nil
	}
}
