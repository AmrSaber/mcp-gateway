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
		Instructions:       "fixture instructions",
		SubscribeHandler:   func(context.Context, *mcp.SubscribeRequest) error { return nil },
		UnsubscribeHandler: func(context.Context, *mcp.UnsubscribeRequest) error { return nil },
		CompletionHandler: func(_ context.Context, req *mcp.CompleteRequest) (*mcp.CompleteResult, error) {
			return &mcp.CompleteResult{Completion: mcp.CompletionResultDetails{Values: []string{req.Params.Ref.Type + ":" + req.Params.Argument.Value}}}, nil
		},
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
	// ask needs the user's answer: it returns an input request first, then uses
	// the answer on the retry.
	server.AddTool(
		&mcp.Tool{Name: "ask", InputSchema: map[string]any{"type": "object"}},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			answer, ok := req.Params.InputResponses["q"].(*mcp.ElicitResult)
			if !ok {
				return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"q": &mcp.ElicitParams{
					Message:         "name?",
					RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}},
				}}}, nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "hello " + answer.Content["name"].(string)}}}, nil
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
func newHost(t *testing.T) *host { return newHostAt(t, "") }

// newHostAt is newHost with the host speaking a given protocol version ("" is
// the latest, 2026-07-28).
func newHostAt(t *testing.T, protocolVersion string) *host {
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
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"name": "amr"}}, nil
		},
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) { updates <- req.Params.URI },
	})
	session, err := client.Connect(ctx, clientTransport, &mcp.ClientSessionOptions{ProtocolVersion: protocolVersion})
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

	// The fixture notifies file:///a and adds a prompt. Under 2026-07-28,
	// Subscribe returns before the gateway has subscribed downstream, so poke
	// until an update arrives.
	var got string
	eventually(t, "a resource update", func() bool {
		if _, err := h.session.CallTool(ctx, &mcp.CallToolParams{Name: "mcp_call", Arguments: map[string]any{"server": "fx", "tool": "poke"}}); err != nil {
			t.Fatalf("poke: %v", err)
		}
		select {
		case got = <-h.updates:
			return true
		case <-time.After(200 * time.Millisecond):
			return false
		}
	})
	if got != gatewayURI {
		t.Errorf("update URI = %q, want %q", got, gatewayURI)
	}

	eventually(t, "refreshed prompt list", func() bool { return slices.Contains(h.promptNames(t), "fx__extra") })
}

// Under 2026-07-28 a subscription is an asynchronous stream, so a rejection is
// only visible on the legacy resources/subscribe call.
func TestNativeSubscribeRejectsForeignURILegacy(t *testing.T) {
	h := newHostAt(t, "2025-11-25")
	if err := h.session.Subscribe(context.Background(), &mcp.SubscribeParams{URI: "file:///a"}); err == nil {
		t.Error("expected an error for a non-gateway URI")
	}
}

func TestNativeSubscriptionLegacyProtocol(t *testing.T) {
	ctx := context.Background()
	h := newHostAt(t, "2025-11-25")
	gatewayURI := "mcp-gateway://fx/file:///a"

	if err := h.session.Subscribe(ctx, &mcp.SubscribeParams{URI: gatewayURI}); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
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
}

// The downstream's input request reaches the host, whose own elicitation UI
// answers it, and the answer travels back to the downstream on the retry.
func TestElicitationPassesThroughToHost(t *testing.T) {
	for _, version := range []string{"", "2025-11-25"} {
		t.Run("protocol "+version, func(t *testing.T) {
			h := newHostAt(t, version)
			res, err := h.session.CallTool(context.Background(), &mcp.CallToolParams{
				Name:      "mcp_call",
				Arguments: map[string]any{"server": "fx", "tool": "ask"},
			})
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if got := res.Content[0].(*mcp.TextContent).Text; got != "hello amr" {
				t.Errorf("result = %q, want %q", got, "hello amr")
			}
		})
	}
}

func TestCompletionForwarded(t *testing.T) {
	ctx := context.Background()
	h := newHost(t)

	// A resource template placeholder, addressed through the gateway URI.
	res, err := h.session.Complete(ctx, &mcp.CompleteParams{
		Ref:      &mcp.CompleteReference{Type: "ref/resource", URI: "mcp-gateway://fx/file:///notes/{id}"},
		Argument: mcp.CompleteParamsArgument{Name: "id", Value: "7"},
	})
	if err != nil || len(res.Completion.Values) != 1 || res.Completion.Values[0] != "ref/resource:7" {
		t.Fatalf("resource completion = %+v, %v", res, err)
	}

	// A prompt argument, addressed by its published name.
	res, err = h.session.Complete(ctx, &mcp.CompleteParams{
		Ref:      &mcp.CompleteReference{Type: "ref/prompt", Name: "fx__hello"},
		Argument: mcp.CompleteParamsArgument{Name: "x", Value: "y"},
	})
	if err != nil || len(res.Completion.Values) != 1 || res.Completion.Values[0] != "ref/prompt:y" {
		t.Fatalf("prompt completion = %+v, %v", res, err)
	}
}

// On 2026-07-28 the host opens a subscriptions/listen stream and the rejection
// is the JSON-RPC error on that stream. The Go client discards it (it only
// fires the request), so the handler is checked directly.
func TestSubscribeHandlerRejectsForeignURI(t *testing.T) {
	n := newNative(proxy.NewManager(&proxy.Config{}))
	req := &mcp.SubscribeRequest{Params: &mcp.SubscribeParams{URI: "file:///a"}}
	if err := n.subscribe(context.Background(), req); err == nil {
		t.Error("expected an error for a non-gateway URI")
	}
	req.Params.URI = "mcp-gateway://nope/file:///a"
	if err := n.subscribe(context.Background(), req); err == nil {
		t.Error("expected an error for an unknown server")
	}
}

// mcp_instructions connects a lazy server and returns what it sent.
func TestInstructionsToolConnectsServer(t *testing.T) {
	h := newHost(t)

	res, err := h.session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "mcp_instructions",
		Arguments: map[string]any{"server": "fx"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Content[0].(*mcp.TextContent).Text; got != "fixture instructions" {
		t.Errorf("instructions = %q", got)
	}

	res, err = h.session.CallTool(context.Background(), &mcp.CallToolParams{Name: "mcp_instructions", Arguments: map[string]any{"server": "nope"}})
	if err == nil && !res.IsError {
		t.Error("expected an error for an unknown server")
	}
}
