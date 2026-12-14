package mcp

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/AmrSaber/mcp-gateway/internal/proxy"
)

// promptSeparator joins server and prompt names: prompts are published as
// "<server>__<prompt>" because the host has no other way to tell them apart.
const promptSeparator = "__"

// native mirrors the resources, templates and prompts of connected fronted
// servers onto the gateway's own MCP server, so hosts use their own resource
// and prompt features instead of gateway tools.
//
// Only connected (expanded) servers are mirrored, to keep lazy loading intact.
// Resources of other servers stay reachable through the catch-all template.
type native struct {
	manager *proxy.Manager
	server  *mcp.Server

	// published records what each server contributed, so a change can replace it.
	lock      sync.Mutex
	published map[string]published
}

type published struct {
	uris      []string
	templates []string
	prompts   []string
}

func newNative(manager *proxy.Manager) *native {
	return &native{manager: manager, published: make(map[string]published)}
}

// catalogChanged replaces everything a server previously published.
func (n *native) catalogChanged(server string, catalog proxy.Catalog) {
	n.lock.Lock()
	defer n.lock.Unlock()

	old := n.published[server]
	n.server.RemoveResources(old.uris...)
	n.server.RemoveResourceTemplates(old.templates...)
	n.server.RemovePrompts(old.prompts...)

	var now published
	for _, r := range catalog.Resources {
		copied := *r
		copied.URI = proxy.GatewayURI(server, r.URI)
		n.server.AddResource(&copied, n.read)
		now.uris = append(now.uris, copied.URI)
	}
	for _, t := range catalog.Templates {
		copied := *t
		copied.URITemplate = proxy.GatewayURI(server, t.URITemplate)
		n.server.AddResourceTemplate(&copied, n.read)
		now.templates = append(now.templates, copied.URITemplate)
	}
	for _, p := range catalog.Prompts {
		copied := *p
		copied.Name = server + promptSeparator + p.Name
		n.server.AddPrompt(&copied, n.promptHandler(server, p.Name))
		now.prompts = append(now.prompts, copied.Name)
	}

	n.published[server] = now
}

// read serves every gateway resource URI: concrete ones, templates and the
// catch-all.
func (n *native) read(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	server, uri, err := proxy.ParseGatewayURI(req.Params.URI)
	if err != nil {
		return nil, err
	}

	// Input responses and state belong to the downstream's own multi round-trip
	// exchange: pass them on, and pass its input requests back to the host.
	result, err := n.manager.ReadResource(ctx, server, &mcp.ReadResourceParams{
		URI:            uri,
		InputResponses: req.Params.InputResponses,
		RequestState:   req.Params.RequestState,
	})
	if err != nil {
		return nil, fmt.Errorf("reading %q from %q: %w", uri, server, err)
	}

	// Contents carry the URI the host asked for, not the downstream's own.
	for _, contents := range result.Contents {
		contents.URI = proxy.GatewayURI(server, contents.URI)
	}

	return result, nil
}

func (n *native) promptHandler(server, name string) mcp.PromptHandler {
	return func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		result, err := n.manager.GetPrompt(ctx, server, &mcp.GetPromptParams{
			Name:           name,
			Arguments:      req.Params.Arguments,
			InputResponses: req.Params.InputResponses,
			RequestState:   req.Params.RequestState,
		})
		if err != nil {
			return nil, fmt.Errorf("getting prompt %q from %q: %w", name, server, err)
		}

		return result, nil
	}
}

func (n *native) subscribe(ctx context.Context, req *mcp.SubscribeRequest) error {
	server, uri, err := proxy.ParseGatewayURI(req.Params.URI)
	if err != nil {
		return err
	}

	return n.manager.Subscribe(ctx, server, uri)
}

func (n *native) unsubscribe(ctx context.Context, req *mcp.UnsubscribeRequest) error {
	server, uri, err := proxy.ParseGatewayURI(req.Params.URI)
	if err != nil {
		return err
	}

	return n.manager.Unsubscribe(ctx, server, uri)
}

// resourceUpdated forwards a downstream update under the gateway URI the host
// subscribed to.
func (n *native) resourceUpdated(server, uri string) {
	params := &mcp.ResourceUpdatedNotificationParams{URI: proxy.GatewayURI(server, uri)}
	_ = n.server.ResourceUpdated(context.Background(), params) // only errors are non-actionable: no subscribers to tell
}

// complete forwards argument completion for prompts and resource templates to
// the server that owns them, translating the gateway names back to downstream
// ones.
func (n *native) complete(ctx context.Context, req *mcp.CompleteRequest) (*mcp.CompleteResult, error) {
	params := *req.Params
	ref := *params.Ref
	params.Ref = &ref

	var server string
	switch ref.Type {
	case "ref/prompt":
		var ok bool
		server, ref.Name, ok = strings.Cut(ref.Name, promptSeparator)
		if !ok {
			return nil, fmt.Errorf("prompt %q is not a gateway prompt: expected <server>%s<prompt>", ref.Name, promptSeparator)
		}
	case "ref/resource":
		var err error
		if server, ref.URI, err = proxy.ParseGatewayURI(ref.URI); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported completion reference %q", ref.Type)
	}

	return n.manager.Complete(ctx, server, &params)
}
