package proxy

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fixtureSession connects a real in-memory server exposing one item of every
// kind, so load() is tested against actual SDK behavior.
func fixtureSession(t *testing.T, withResources, withPrompts bool) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()

	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "0"}, nil)
	server.AddTool(
		&mcp.Tool{Name: "notes", Description: "a tool", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{}, nil
		},
	)
	if withResources {
		server.AddResource(
			&mcp.Resource{Name: "notes-index", URI: "file:///notes", Description: "index of notes"},
			func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, Text: "hello"}}}, nil
			},
		)
		server.AddResourceTemplate(
			&mcp.ResourceTemplate{Name: "note", URITemplate: "file:///notes/{id}", Description: "one note"},
			func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, Text: "note"}}}, nil
			},
		)
	}
	if withPrompts {
		server.AddPrompt(
			&mcp.Prompt{Name: "notes", Description: "summarize notes", Arguments: []*mcp.PromptArgument{{Name: "topic", Required: true}}},
			func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
				return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{
					{Role: "user", Content: &mcp.TextContent{Text: "about " + req.Params.Arguments["topic"]}},
				}}, nil
			},
		)
	}

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	return session
}

func TestLoadListsEveryKind(t *testing.T) {
	down, err := load(context.Background(), "srv", fixtureSession(t, true, true))
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if len(down.tools) != 1 || len(down.resources) != 1 || len(down.templates) != 1 || len(down.prompts) != 1 {
		t.Fatalf("got %d tools, %d resources, %d templates, %d prompts; want 1 of each",
			len(down.tools), len(down.resources), len(down.templates), len(down.prompts))
	}
}

func TestLoadSkipsUnadvertisedCapabilities(t *testing.T) {
	down, err := load(context.Background(), "srv", fixtureSession(t, false, false))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(down.resources)+len(down.templates)+len(down.prompts) != 0 {
		t.Errorf("expected no resources, templates or prompts")
	}
}

func TestScoreEntriesKindFilterAndSharedNames(t *testing.T) {
	down, err := load(context.Background(), "srv", fixtureSession(t, true, true))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	terms := []string{"notes"}

	// The tool and the prompt share the name "notes": both appear, told apart by kind.
	all := scoreEntries("srv", down.entries(), "", terms)
	kinds := map[Kind]bool{}
	for _, s := range all {
		kinds[s.Ref.Kind] = true
	}
	for _, want := range []Kind{KindTool, KindResource, KindTemplate, KindPrompt} {
		if !kinds[want] {
			t.Errorf("no %s in unfiltered results", want)
		}
	}

	only := scoreEntries("srv", down.entries(), KindPrompt, terms)
	if len(only) != 1 || only[0].Ref.Kind != KindPrompt {
		t.Errorf("kind filter = %+v, want exactly the prompt", only)
	}

	// Prompt arguments are searchable like an input schema.
	byArg := scoreEntries("srv", down.entries(), KindPrompt, []string{"topic"})
	if len(byArg) != 1 || !equal(byArg[0].Ref.MatchedFields, []string{"input schema"}) {
		t.Errorf("argument search = %+v", byArg)
	}
}

func TestDescribeRequiresMatchingKind(t *testing.T) {
	down := &Downstream{
		tools:   []*mcp.Tool{{Name: "notes"}},
		prompts: []*mcp.Prompt{{Name: "notes", Description: "prompt"}},
	}
	mgr := NewManager(&Config{Servers: map[string]ServerConfig{"srv": {}}})
	mgr.sessions["srv"] = down

	prompt, err := mgr.Describe(context.Background(), "srv", KindPrompt, "notes")
	if err != nil {
		t.Fatalf("describe prompt: %v", err)
	}
	if p, ok := prompt.(*mcp.Prompt); !ok || p.Description != "prompt" {
		t.Errorf("got %#v, want the prompt", prompt)
	}

	if _, err := mgr.Describe(context.Background(), "srv", KindResource, "notes"); err == nil {
		t.Error("expected not-found error for the wrong kind")
	}
}

func TestReadResourceAndGetPrompt(t *testing.T) {
	ctx := context.Background()
	session := fixtureSession(t, true, true)
	down, err := load(ctx, "srv", session)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	mgr := NewManager(&Config{Servers: map[string]ServerConfig{"srv": {}}})
	mgr.sessions["srv"] = down

	read, err := mgr.ReadResource(ctx, "srv", &mcp.ReadResourceParams{URI: "file:///notes/42"})
	if err != nil || len(read.Contents) != 1 || read.Contents[0].Text != "note" {
		t.Errorf("ReadResource = %+v, %v", read, err)
	}

	prompt, err := mgr.GetPrompt(ctx, "srv", &mcp.GetPromptParams{Name: "notes", Arguments: map[string]string{"topic": "go"}})
	if err != nil || len(prompt.Messages) != 1 {
		t.Fatalf("GetPrompt = %+v, %v", prompt, err)
	}
	if text := prompt.Messages[0].Content.(*mcp.TextContent).Text; text != "about go" {
		t.Errorf("prompt text = %q", text)
	}
}

func TestParseKind(t *testing.T) {
	if k, err := ParseKind(" Prompt "); err != nil || k != KindPrompt {
		t.Errorf("ParseKind = %q, %v", k, err)
	}
	if _, err := ParseKind("nope"); err == nil {
		t.Error("expected error for unknown kind")
	}
}
