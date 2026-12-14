package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/AmrSaber/mcp-gateway/internal/proxy"
)

// ReadArgs are the inputs to mcp_read.
type ReadArgs struct {
	Server string `json:"server" jsonschema:"the server the resource belongs to (from mcp_search results)."`
	URI    string `json:"uri" jsonschema:"the resource URI to read. For a resource, its URI as returned by mcp_search; for a template, the URI template with its placeholders filled in."`
}

func readTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "mcp_read",
		Description: "Read a resource from one of the MCP servers fronted by the gateway. " +
			"Pass the 'uri' of a resource (as returned by mcp_search), or a URI built by filling in " +
			"a resource template's placeholders. Returns the resource contents.",
	}
}

func readHandler(manager *proxy.Manager) func(context.Context, *mcp.CallToolRequest, ReadArgs) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, args ReadArgs) (*mcp.CallToolResult, any, error) {
		result, err := manager.ReadResource(ctx, args.Server, args.URI)
		if err != nil {
			return nil, nil, fmt.Errorf("reading resource: %w", err)
		}

		out := &mcp.CallToolResult{}
		for _, contents := range result.Contents {
			out.Content = append(out.Content, resourceContent(contents))
		}

		return out, nil, nil
	}
}

// resourceContent maps resource contents onto the closest tool-result content:
// text as text, images and audio natively, anything else embedded.
func resourceContent(contents *mcp.ResourceContents) mcp.Content {
	switch {
	case contents.Blob == nil:
		return &mcp.TextContent{Text: contents.Text}
	case strings.HasPrefix(contents.MIMEType, "image/"):
		return &mcp.ImageContent{Data: contents.Blob, MIMEType: contents.MIMEType}
	case strings.HasPrefix(contents.MIMEType, "audio/"):
		return &mcp.AudioContent{Data: contents.Blob, MIMEType: contents.MIMEType}
	default:
		return &mcp.EmbeddedResource{Resource: contents}
	}
}
