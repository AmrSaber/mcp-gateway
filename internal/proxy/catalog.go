package proxy

import (
	"encoding/json"
	"fmt"
	"iter"
	"log"
	"strings"
)

// Kind is the type of item a fronted server exposes.
type Kind string

const (
	KindTool     Kind = "tool"
	KindResource Kind = "resource"
	KindTemplate Kind = "template"
	KindPrompt   Kind = "prompt"
)

// KindNames is the user-facing list of valid kinds, for descriptions and errors.
const KindNames = "tool, resource, template, prompt"

// ParseKind validates a kind string (case-insensitive).
func ParseKind(s string) (Kind, error) {
	switch kind := Kind(strings.ToLower(strings.TrimSpace(s))); kind {
	case KindTool, KindResource, KindTemplate, KindPrompt:
		return kind, nil
	}
	return "", fmt.Errorf("unknown kind %q: must be one of %s", s, KindNames)
}

// entry is the kind-independent view of a downstream item that search scores.
type entry struct {
	kind Kind
	// id is what the agent passes back to mcp_describe / mcp_call: tool or
	// prompt name, resource URI, or URI template.
	id string
	// label is the display name, searched together with id. Empty for tools.
	label string
	// uri is the gateway URI hosts read, for resources and templates.
	uri    string
	desc   string
	schema string // serialized input schema or prompt arguments
}

// entries flattens everything the downstream exposes into searchable entries.
func (down *Downstream) entries() []entry {
	var out []entry

	for _, t := range down.tools {
		out = append(out, entry{kind: KindTool, id: t.Name, desc: t.Description, schema: toJSON(t.InputSchema)})
	}
	for _, r := range down.resources {
		out = append(out, entry{kind: KindResource, id: r.URI, uri: GatewayURI(down.name, r.URI), label: labelOf(r.Title, r.Name), desc: r.Description})
	}
	for _, t := range down.templates {
		out = append(out, entry{kind: KindTemplate, id: t.URITemplate, uri: GatewayURI(down.name, t.URITemplate), label: labelOf(t.Title, t.Name), desc: t.Description})
	}
	for _, p := range down.prompts {
		out = append(out, entry{kind: KindPrompt, id: p.Name, label: p.Title, desc: p.Description, schema: toJSON(p.Arguments)})
	}

	return out
}

// lookup returns what mcp_describe shows for one item: a tool's input schema,
// or the full definition of a resource, template or prompt.
func (down *Downstream) lookup(kind Kind, id string) (any, bool) {
	switch kind {
	case KindTool:
		for _, t := range down.tools {
			if t.Name == id {
				return t.InputSchema, true
			}
		}
	case KindResource:
		for _, r := range down.resources {
			if r.URI == id {
				return r, true
			}
		}
	case KindTemplate:
		for _, t := range down.templates {
			if t.URITemplate == id {
				return t, true
			}
		}
	case KindPrompt:
		for _, p := range down.prompts {
			if p.Name == id {
				return p, true
			}
		}
	}
	return nil, false
}

func labelOf(title, name string) string {
	if title != "" {
		return title
	}
	return name
}

// toJSON renders a value for substring matching; nil and unmarshalable values
// yield "".
func toJSON(v any) string {
	if v == nil {
		return ""
	}
	raw, err := json.Marshal(v)
	if err != nil || string(raw) == "null" {
		return ""
	}
	return string(raw)
}

// collect drains a paginated SDK iterator, returning what it gathered so far
// alongside the first error.
func collect[T any](seq iter.Seq2[T, error]) ([]T, error) {
	var out []T
	for item, err := range seq {
		if err != nil {
			return out, err
		}
		out = append(out, item)
	}
	return out, nil
}

// collectOptional is collect for optional capabilities: a failure is logged and
// whatever was gathered is kept, so a flaky resource or prompt listing never
// blocks a server's tools.
func collectOptional[T any](server, what string, seq iter.Seq2[T, error]) []T {
	items, err := collect(seq)
	if err != nil {
		log.Printf("listing %s for %q: %v", what, server, err)
	}
	return items
}
