// Package mcp wires the mcp-gateway proxy onto an MCP server: five meta-tools
// for discovering and calling tools, plus native resources, prompts and
// subscriptions mirrored from the fronted servers (see native.go). These are
// thin controllers over the proxy.Manager service.
package mcp

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/AmrSaber/mcp-gateway/internal/proxy"
)

// NewServer builds the gateway's MCP server, backed by Manager.
func NewServer(manager *proxy.Manager) *mcp.Server {
	n := newNative(manager)

	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-gateway", Version: "0.1.0"}, &mcp.ServerOptions{
		// Declared up front, because fronted servers (and their prompts and
		// resources) appear after the host has initialized.
		Capabilities: &mcp.ServerCapabilities{
			Tools:     &mcp.ToolCapabilities{ListChanged: true},
			Resources: &mcp.ResourceCapabilities{ListChanged: true},
			Prompts:   &mcp.PromptCapabilities{ListChanged: true},
		},
		CompletionHandler:  n.complete,
		SubscribeHandler:   n.subscribe,
		UnsubscribeHandler: n.unsubscribe,
	})
	n.server = server

	mcp.AddTool(server, serversTool(), serversHandler(manager))
	mcp.AddTool(server, instructionsTool(), instructionsHandler(manager))
	mcp.AddTool(server, searchTool(), searchHandler(manager))
	mcp.AddTool(server, describeTool(), describeHandler(manager))
	mcp.AddTool(server, callTool(), callHandler(manager))

	server.AddResourceTemplate(&mcp.ResourceTemplate{
		Name:        "gateway-resource",
		Title:       "Any fronted resource",
		URITemplate: proxy.GatewayURITemplate,
		Description: "Read any resource of a fronted MCP server, connecting the server if needed. " +
			"Use the 'uri' returned by mcp_search, or build it as mcp-gateway://<server>/<resource uri>.",
	}, n.read)

	manager.SetHooks(proxy.Hooks{
		CatalogChanged:  n.catalogChanged,
		ResourceUpdated: n.resourceUpdated,
	})

	return server
}
