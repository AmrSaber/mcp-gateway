package mcp

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/AmrSaber/mcp-gateway/internal/proxy"
)

const fixtureEnv = "MCP_GATEWAY_TEST_FIXTURE"

// TestMain doubles as the fronted server: the tests spawn this binary as a real
// stdio downstream, so connect, notifications and teardown are the real thing.
func TestMain(m *testing.M) {
	if os.Getenv(fixtureEnv) != "" {
		runFixture()
		return
	}
	os.Exit(m.Run())
}

func runFixture() {
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "0"}, &mcp.ServerOptions{
		SubscribeHandler:   func(context.Context, *mcp.SubscribeRequest) error { return nil },
		UnsubscribeHandler: func(context.Context, *mcp.UnsubscribeRequest) error { return nil },
	})

	// poke notifies subscribers of file:///a and adds a prompt (a list change).
	server.AddTool(
		&mcp.Tool{Name: "poke", InputSchema: map[string]any{"type": "object"}},
		func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			server.AddPrompt(&mcp.Prompt{Name: "extra"}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
				return &mcp.GetPromptResult{}, nil
			})
			_ = server.ResourceUpdated(ctx, &mcp.ResourceUpdatedNotificationParams{URI: "file:///a"})
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
		},
	)
	server.AddResource(&mcp.Resource{Name: "a", URI: "file:///a"}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, Text: "contents of a"}}}, nil
	})
	server.AddResourceTemplate(&mcp.ResourceTemplate{Name: "note", URITemplate: "file:///notes/{id}"}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, Text: "a note"}}}, nil
	})
	server.AddPrompt(&mcp.Prompt{Name: "hello"}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: "hi"}}}}, nil
	})

	_ = server.Run(context.Background(), &mcp.StdioTransport{})
}

type host struct {
	session *mcp.ClientSession
	updates chan string
	manager *proxy.Manager
}

// newHost connects an in-memory host to a gateway fronting one fixture server.
func newHost(t *testing.T) *host {
	t.Helper()
	ctx := context.Background()

	config := &proxy.Config{Servers: map[string]proxy.ServerConfig{
		"fx": {Description: "fixture", Server: proxy.ServerSpec{
			Command:     []string{os.Args[0]},
			Environment: map[string]string{fixtureEnv: "1"},
		}},
	}}
	manager := proxy.NewManager(config)
	t.Cleanup(manager.Close)
	gateway := NewServer(manager)

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := gateway.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("gateway connect: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	updates := make(chan string, 10)
	client := mcp.NewClient(&mcp.Implementation{Name: "host", Version: "0"}, &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) { updates <- req.Params.URI },
	})
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("host connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	return &host{session: session, updates: updates, manager: manager}
}

func (h *host) resourceURIs(t *testing.T) []string {
	t.Helper()
	var uris []string
	for r, err := range h.session.Resources(context.Background(), nil) {
		if err != nil {
			t.Fatalf("list resources: %v", err)
		}
		uris = append(uris, r.URI)
	}
	return uris
}

func (h *host) promptNames(t *testing.T) []string {
	t.Helper()
	var names []string
	for p, err := range h.session.Prompts(context.Background(), nil) {
		if err != nil {
			t.Fatalf("list prompts: %v", err)
		}
		names = append(names, p.Name)
	}
	return names
}

// eventually polls cond, since list refreshes and notifications are asynchronous.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestNativeLazyThenMirrored(t *testing.T) {
	ctx := context.Background()
	h := newHost(t)

	// Before the server is expanded nothing of it is listed: lazy loading holds.
	if got := h.resourceURIs(t); len(got) != 0 {
		t.Fatalf("resources before expansion = %v, want none", got)
	}
	if got := h.promptNames(t); len(got) != 0 {
		t.Fatalf("prompts before expansion = %v, want none", got)
	}

	// The catch-all template reads a resource on a server that isn't connected,
	// which expands it.
	read, err := h.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "mcp-gateway://fx/file:///a"})
	if err != nil {
		t.Fatalf("read via catch-all: %v", err)
	}
	if read.Contents[0].Text != "contents of a" || read.Contents[0].URI != "mcp-gateway://fx/file:///a" {
		t.Errorf("read = %+v", read.Contents[0])
	}

	// Now the server's resources and prompts are mirrored, namespaced.
	eventually(t, "mirrored resource", func() bool {
		return slices.Contains(h.resourceURIs(t), "mcp-gateway://fx/file:///a")
	})
	eventually(t, "mirrored prompt", func() bool { return slices.Contains(h.promptNames(t), "fx__hello") })

	prompt, err := h.session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "fx__hello"})
	if err != nil || len(prompt.Messages) != 1 {
		t.Fatalf("get prompt = %+v, %v", prompt, err)
	}

	// A downstream template resolves through the gateway.
	note, err := h.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "mcp-gateway://fx/file:///notes/7"})
	if err != nil || note.Contents[0].Text != "a note" {
		t.Fatalf("read template = %+v, %v", note, err)
	}
}

func TestNativeSubscriptionAndListRefresh(t *testing.T) {
	ctx := context.Background()
	h := newHost(t)
	gatewayURI := "mcp-gateway://fx/file:///a"

	if err := h.session.Subscribe(ctx, &mcp.SubscribeParams{URI: gatewayURI}); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	// The fixture notifies file:///a and adds a prompt.
	if _, err := h.session.CallTool(ctx, &mcp.CallToolParams{Name: "mcp_call", Arguments: map[string]any{"server": "fx", "tool": "poke"}}); err != nil {
		t.Fatalf("poke: %v", err)
	}

	select {
	case got := <-h.updates:
		if got != gatewayURI {
			t.Errorf("update URI = %q, want %q", got, gatewayURI)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no resource update reached the host")
	}

	eventually(t, "refreshed prompt list", func() bool { return slices.Contains(h.promptNames(t), "fx__extra") })
}

func TestNativeSubscribeRejectsForeignURI(t *testing.T) {
	h := newHost(t)
	if err := h.session.Subscribe(context.Background(), &mcp.SubscribeParams{URI: "file:///a"}); err == nil {
		t.Error("expected an error for a non-gateway URI")
	}
}
