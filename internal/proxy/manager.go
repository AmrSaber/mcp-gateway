// Package proxy handles coordination and communication with the fronted MCP servers.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sync/singleflight"
)

// Manager owns the downstream MCP servers: it spawns their subprocesses,
// connects over stdio, caches the sessions for the process lifetime, and holds
// the collected tool list. All heavy lifting lives here; the cmd/ and mcp/
// controllers are thin wrappers over this.
type Manager struct {
	config *Config

	lock     sync.RWMutex
	sessions map[string]*Downstream // keyed by server name

	// connecting dedupes concurrent ensure() calls for the same server so a
	// server is connected (subprocess spawned) at most once, even under
	// parallel Start / concurrent requests.
	connecting singleflight.Group

	// instructions persists server instructions for `servers list`; nil disables it.
	instructions *InstructionsCache

	// hooks must be set (SetHooks) before Start.
	hooks Hooks

	// refreshLock serializes list refreshes so concurrent change notifications
	// can't apply an older listing over a newer one.
	refreshLock sync.Mutex

	// subs records the subscriptions we hold per server, so they can be
	// restored when a dead server reconnects.
	subsLock sync.Mutex
	subs     map[string]map[string]struct{}
}

// Downstream is one connected (or connectable) fronted server.
type Downstream struct {
	name      string
	session   *mcp.ClientSession
	tools     []*mcp.Tool
	resources []*mcp.Resource
	templates []*mcp.ResourceTemplate
	prompts   []*mcp.Prompt

	// canSubscribe is whether the server supports resource subscriptions.
	canSubscribe bool

	// done closes when the connection ends (for example the subprocess exits).
	// Liveness can't use ping: protocol 2026-07-28 removed it.
	done chan struct{}
}

// Catalog is what a connected server exposes beyond tools. The gateway
// publishes it natively, so hosts use their own resource and prompt features.
type Catalog struct {
	Resources []*mcp.Resource
	Templates []*mcp.ResourceTemplate
	Prompts   []*mcp.Prompt
}

// Hooks lets the gateway's MCP server mirror what happens downstream. Both
// fire only for servers that are connected (expanded), never for lazy ones.
type Hooks struct {
	// CatalogChanged fires after a server connects and whenever it reports a
	// list change.
	CatalogChanged func(server string, catalog Catalog)
	// ResourceUpdated fires when a subscribed downstream resource changes.
	ResourceUpdated func(server, uri string)
}

// connHooks are the callbacks a downstream connection invokes on notifications.
type connHooks struct {
	listChanged     func()
	resourceUpdated func(uri string)
}

// Ref is a search result: an item paired with its owning server and kind.
//
// Name is the identifier to pass back to mcp_describe and mcp_call: the tool or
// prompt name, the resource URI, or the resource URI template. Title is the
// display name of resources, templates and prompts, when there is one. URI is
// set for resources and templates: it is what the host's own resource tools
// read (for a template, with the placeholders filled in).
//
// Matched lists which of the caller's query terms hit this item. MatchedFields
// lists which fields those hits landed in ("name", "description", "input
// schema"). Together they let the agent judge relevance and know where to look:
// a hit in "input schema" means the capability is buried in a parameter (mega-
// tools that wrap many sub-operations often hide routes/options in a parameter
// description) — the agent should call mcp_describe to see it, since the schema
// is deliberately NOT returned here (keeps results lean).
type Ref struct {
	Server        string   `json:"server"`
	Kind          Kind     `json:"kind"`
	Name          string   `json:"name"`
	Title         string   `json:"title,omitempty"`
	URI           string   `json:"uri,omitempty"`
	Description   string   `json:"description"`
	Matched       []string `json:"matched"`
	MatchedFields []string `json:"matchedFields"`
}

// ServerInfo is one entry for `servers list` and plugin injection.
type ServerInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Instructions are what the server sent on a past connect, when known.
	Instructions string `json:"instructions,omitempty"`
}

// NewManager builds a manager from config. It does not spawn anything yet —
// call Start to connect eager servers.
func NewManager(config *Config) *Manager {
	return &Manager{
		config:   config,
		sessions: make(map[string]*Downstream),
		subs:     make(map[string]map[string]struct{}),
	}
}

// SetInstructionsCache makes the manager record the instructions of every server
// it connects. Call it before Start.
func (manager *Manager) SetInstructionsCache(cache *InstructionsCache) { manager.instructions = cache }

// SetHooks registers the callbacks for downstream changes. Call it before Start.
func (manager *Manager) SetHooks(hooks Hooks) { manager.hooks = hooks }

// Start connects all enabled servers whose spawn mode is eager. Lazy servers
// are connected on first use (see ensure).
func (manager *Manager) Start() error {
	var wg sync.WaitGroup
	var errsLock sync.Mutex
	var errs []error

	for name, srv := range manager.config.Servers {
		if !srv.isEnabled() || srv.Spawn != spawnEager {
			continue
		}

		wg.Go(func() {
			if _, err := manager.ensure(name); err != nil {
				errsLock.Lock()
				errs = append(errs, fmt.Errorf("connecting %q: %w", name, err))
				errsLock.Unlock()
			}
		})
	}

	wg.Wait()
	return errors.Join(errs...)
}

// Close shuts down every connected downstream. session.Close does the stdio-spec
// teardown itself (close stdin, wait, then SIGTERM, then SIGKILL); it's
// synchronous so callers can defer it and know the subprocesses are gone.
func (manager *Manager) Close() {
	manager.lock.Lock()
	defer manager.lock.Unlock()

	var wg sync.WaitGroup

	for _, down := range manager.sessions {
		if down.session != nil {
			wg.Go(func() { _ = down.session.Close() })
		}
	}

	wg.Wait()
	manager.sessions = make(map[string]*Downstream)
}

// Servers returns the enabled servers' name + description, for `servers list`
// and plugin injection. Independent of connection state. Instructions come from
// the cache, so only servers that connected at some point have them.
func (manager *Manager) Servers() []ServerInfo {
	var cached map[string]string
	if manager.instructions != nil {
		cached = manager.instructions.Load()
	}

	var out []ServerInfo
	for name, srv := range manager.config.Servers {
		if !srv.isEnabled() {
			continue
		}

		out = append(out, ServerInfo{Name: name, Description: srv.Description, Instructions: cached[name]})
	}

	return out
}

// Search limits: results default to DefaultSearchLimit and the caller may raise
// the limit up to MaxSearchLimit. Asking for more fails rather than silently
// clamping, so the caller knows their request wasn't honoured.
const (
	DefaultSearchLimit = 15
	MaxSearchLimit     = 50
)

// Field weights for scoring (binary per field: a term either hits a field or it
// does not — occurrence count is ignored, as repetition in tool metadata
// signals verbosity, not relevance).
const (
	scoreName        = 6
	scoreDescription = 3
	scoreSchema      = 1
)

// itemScore is the internal ranking record for one matched item.
type itemScore struct {
	Ref          Ref
	TermsMatched int // distinct query terms that hit (primary sort key)
	Score        int // field-weighted score (tiebreak)
}

// Search finds fronted tools, resources, resource templates and prompts
// matching the query terms, ranked by relevance.
//
// Queries must contain at least one non-blank term — an empty query fails
// rather than returning everything, since dumping all items would defeat the
// gateway's whole point (keeping them out of the agent's context). Limit
// defaults to DefaultSearchLimit when <= 0 and may
// not exceed MaxSearchLimit (exceeding it is an error, not a silent clamp). When
// serverFilter is non-empty, results are limited to that server; when kindFilter
// is non-empty, to that kind (see ParseKind).
//
// Ranking is breadth-first: items are sorted by the number of distinct query
// terms they match (coverage of the caller's intent), then by a field-weighted
// score (name 6 > description 3 > schema 1) as a tiebreak, then by name for
// stability. Matching considers name (plus title) + description + serialized
// input schema or prompt arguments so capabilities buried in parameter schemas
// are still found; the schema itself is not returned (see Ref).
func (manager *Manager) Search(ctx context.Context, queries []string, serverFilter, kindFilter string, limit int) ([]Ref, error) {
	terms := normalizeTerms(queries)
	if len(terms) == 0 {
		return nil, fmt.Errorf("search requires at least one non-blank query term")
	}

	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxSearchLimit {
		return nil, fmt.Errorf("limit %d exceeds the maximum of %d", limit, MaxSearchLimit)
	}

	var kind Kind
	if kindFilter != "" {
		var err error
		if kind, err = ParseKind(kindFilter); err != nil {
			return nil, err
		}
	}

	// Iterate config, not sessions: sessions omits not-yet-connected lazy servers.
	var scored []itemScore
	for name, server := range manager.config.Servers {
		if !server.isEnabled() || (serverFilter != "" && name != serverFilter) {
			continue
		}

		down, err := manager.ensure(name)
		if err != nil {
			return nil, fmt.Errorf("error connecting to %q: %w", name, err)
		}

		scored = append(scored, scoreEntries(name, down.entries(), kind, terms)...)
	}

	sortByRelevance(scored)

	if len(scored) > limit {
		scored = scored[:limit]
	}

	out := make([]Ref, len(scored))
	for i, s := range scored {
		out[i] = s.Ref
	}
	return out, nil
}

// normalizeTerms lowercases, trims, and drops blank query terms.
func normalizeTerms(queries []string) []string {
	terms := make([]string, 0, len(queries))
	for _, q := range queries {
		if trimmed := strings.TrimSpace(strings.ToLower(q)); trimmed != "" {
			terms = append(terms, trimmed)
		}
	}
	return terms
}

// scoreEntries scores every entry of one server against the (already
// normalized) terms and returns only those matching at least one term. An empty
// kind matches every kind.
func scoreEntries(server string, entries []entry, kind Kind, terms []string) []itemScore {
	var out []itemScore
	for _, e := range entries {
		if kind != "" && e.kind != kind {
			continue
		}
		if s, ok := scoreEntry(server, e, terms); ok {
			out = append(out, s)
		}
	}
	return out
}

// scoreEntry computes the relevance of one entry against the terms. It matches
// each term independently against three fields — name (id plus title),
// description, and the serialized input schema — and awards field weights
// (binary per field). It returns the Ref plus the ranking keys, and ok=false if
// nothing matched.
func scoreEntry(server string, e entry, terms []string) (itemScore, bool) {
	name := strings.ToLower(e.id + " " + e.label)
	desc := strings.ToLower(e.desc)
	schema := strings.ToLower(e.schema)

	var matched []string
	score := 0
	hitName, hitDesc, hitSchema := false, false, false

	for _, term := range terms {
		inName := strings.Contains(name, term)
		inDesc := strings.Contains(desc, term)
		inSchema := strings.Contains(schema, term)

		if !inName && !inDesc && !inSchema {
			continue
		}

		matched = append(matched, term)
		if inName {
			score += scoreName
			hitName = true
		}
		if inDesc {
			score += scoreDescription
			hitDesc = true
		}
		if inSchema {
			score += scoreSchema
			hitSchema = true
		}
	}

	if len(matched) == 0 {
		return itemScore{}, false
	}

	// Field labels in fixed name→description→schema order.
	var fields []string
	if hitName {
		fields = append(fields, "name")
	}
	if hitDesc {
		fields = append(fields, "description")
	}
	if hitSchema {
		fields = append(fields, "input schema")
	}

	return itemScore{
		Ref: Ref{
			Server:        server,
			Kind:          e.kind,
			Name:          e.id,
			Title:         e.label,
			URI:           e.uri,
			Description:   e.desc,
			Matched:       matched,
			MatchedFields: fields,
		},
		TermsMatched: len(matched),
		Score:        score,
	}, true
}

// sortByRelevance orders results breadth-first: more distinct terms matched
// first, then higher field-weighted score, then name for a stable order.
func sortByRelevance(scored []itemScore) {
	sort.SliceStable(scored, func(i, j int) bool {
		a, b := scored[i], scored[j]
		if a.TermsMatched != b.TermsMatched {
			return a.TermsMatched > b.TermsMatched
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.Ref.Name < b.Ref.Name
	})
}

// Describe returns the full definition of one item on one server: a tool's
// input schema, or the resource, template or prompt itself. Kind is required so
// that items sharing a name are never confused.
func (manager *Manager) Describe(_ context.Context, server string, kind Kind, id string) (any, error) {
	down, err := manager.ensure(server)
	if err != nil {
		return nil, err
	}

	if def, ok := down.lookup(kind, id); ok {
		return def, nil
	}

	return nil, fmt.Errorf("%s %q not found on server %q", kind, id, server)
}

// Call invokes a downstream tool and returns its raw result, which may ask for
// more input (multi round-trip). The request ctx drives the tool call itself but
// not connecting — subprocess lifetime is the manager's.
func (manager *Manager) Call(ctx context.Context, server string, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	down, err := manager.ensure(server)
	if err != nil {
		return nil, err
	}

	return down.session.CallTool(ctx, params)
}

// ensure returns a live connected downstream, connecting it on first use and
// reconnecting it if the cached subprocess has died. Safe to call repeatedly and
// concurrently; the connection is cached and concurrent callers for the same
// server share a single connect via singleflight.
func (manager *Manager) ensure(name string) (*Downstream, error) {
	manager.lock.RLock()
	down, ok := manager.sessions[name]
	manager.lock.RUnlock()
	if ok {
		// A cached session may point at a dead subprocess; ping before reusing,
		// else evict and reconnect.
		if sessionAlive(down) {
			return down, nil
		}

		manager.lock.Lock()
		if manager.sessions[name] == down {
			delete(manager.sessions, name)
		}
		manager.lock.Unlock()
	}

	// Slow path: connect outside the map lock so different servers connect in
	// parallel, and dedupe concurrent connects of the same server.
	res, err, _ := manager.connecting.Do(name, func() (any, error) {
		// Re-check under lock: a prior singleflight winner may have populated it.
		manager.lock.RLock()
		if down, ok := manager.sessions[name]; ok {
			manager.lock.RUnlock()
			return down, nil
		}

		srv, ok := manager.config.Servers[name]
		manager.lock.RUnlock()

		if !ok {
			return nil, fmt.Errorf("unknown server %q", name)
		}
		if !srv.isEnabled() {
			return nil, fmt.Errorf("server %q is disabled", name)
		}

		down, err := connect(name, srv, manager.connHooks(name))
		if err != nil {
			return nil, err
		}

		manager.lock.Lock()
		manager.sessions[name] = down
		manager.lock.Unlock()

		manager.afterConnect(name, down)
		return down, nil
	})

	if err != nil {
		return nil, err
	}

	return res.(*Downstream), nil
}

// sessionAlive reports whether a cached downstream's connection is still open.
// A nil session is a test stub and counts as alive. It's a var so tests can
// simulate a dead subprocess.
var sessionAlive = func(down *Downstream) bool {
	if down.session == nil {
		return true
	}

	select {
	case <-down.done:
		return false
	default:
		return true
	}
}

// connect performs the MCP handshake and lists tools, resources, templates and
// prompts over the server's
// transport: a spawned stdio subprocess for local servers, or streamable HTTP
// for remote (URL) servers. It is a var so tests can stub it without spawning
// real subprocesses. The handshake is bounded by srv.Timeout; the subprocess
// lifetime is not tied to any context (see transportFor).
var connect = func(name string, srv ServerConfig, hooks connHooks) (*Downstream, error) {
	transport, err := transportFor(context.Background(), srv.Server)
	if err != nil {
		return nil, fmt.Errorf("configuring transport for %q: %w", name, err)
	}

	connectCtx, cancel := context.WithTimeout(context.Background(), srv.Timeout.orDefault())
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "mcp-gateway", Version: "0.1.0"}, &mcp.ClientOptions{
		// Input requests (elicitation) from a downstream server are passed on to
		// the host instead of being answered here, so the host's own UI handles them.
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
		// Only elicitation can be passed on: it is the one input request hosts like
		// opencode support. Declaring sampling or roots would make servers rely on
		// features the host may lack.
		Capabilities: &mcp.ClientCapabilities{
			Elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}, URL: &mcp.URLElicitationCapabilities{}},
		},
		ToolListChangedHandler:     func(context.Context, *mcp.ToolListChangedRequest) { hooks.listChanged() },
		PromptListChangedHandler:   func(context.Context, *mcp.PromptListChangedRequest) { hooks.listChanged() },
		ResourceListChangedHandler: func(context.Context, *mcp.ResourceListChangedRequest) { hooks.listChanged() },
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
			hooks.resourceUpdated(req.Params.URI)
		},
	})

	session, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("connecting to %q: %w", name, err)
	}

	down, err := load(connectCtx, name, session)
	if err != nil {
		_ = session.Close()
		return nil, err
	}

	return down, nil
}

// load lists what a connected server exposes. Tools are always listed.
// Resources, templates and prompts are optional: they are listed only when the
// server advertises them, and a listing failure is logged instead of failing the
// connection.
func load(ctx context.Context, name string, session *mcp.ClientSession) (*Downstream, error) {
	tools, err := collect(session.Tools(ctx, nil))
	if err != nil {
		return nil, fmt.Errorf("listing tools for %q: %w", name, err)
	}

	down := &Downstream{name: name, session: session, tools: tools, done: make(chan struct{})}
	go func() {
		_ = session.Wait()
		close(down.done)
	}()

	var caps mcp.ServerCapabilities
	if init := session.InitializeResult(); init != nil && init.Capabilities != nil {
		caps = *init.Capabilities
	}
	if caps.Resources != nil {
		down.canSubscribe = caps.Resources.Subscribe
		down.resources = collectOptional(name, "resources", session.Resources(ctx, nil))
		down.templates = collectOptional(name, "resource templates", session.ResourceTemplates(ctx, nil))
	}
	if caps.Prompts != nil {
		down.prompts = collectOptional(name, "prompts", session.Prompts(ctx, nil))
	}

	return down, nil
}

// transportFor builds the MCP transport for a server spec: a CommandTransport
// spawning a stdio subprocess for local servers, or a StreamableClientTransport
// for remote (URL) servers.
//
// It resolves {env:...}/{cmd:...} interpolation in two phases (see interpolate):
// Environment values are resolved first against the process env, the resolved
// map is then merged over the process env, and that merged env is used both as
// the subprocess environment and as the resolution source for the remaining
// values (command args, headers, oauth). This lets a header reference an
// environment value that is itself computed by a {cmd:...}.
//
// The local subprocess is spawned with plain exec.Command, not bound to ctx, so
// its lifetime is owned by Manager.Close.
func transportFor(ctx context.Context, spec ServerSpec) (mcp.Transport, error) {
	resolvedEnv, err := interpolateMap(ctx, spec.Environment, os.Environ())
	if err != nil {
		return nil, fmt.Errorf("resolving environment: %w", err)
	}
	merged := mergeEnv(resolvedEnv)

	if spec.isRemote() {
		return remoteTransport(ctx, spec, merged)
	}

	args, err := interpolateSlice(ctx, spec.Command, merged)
	if err != nil {
		return nil, fmt.Errorf("resolving command: %w", err)
	}

	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = merged
	return &mcp.CommandTransport{Command: cmd}, nil
}

// connHooks returns the notification callbacks for one downstream connection.
func (manager *Manager) connHooks(name string) connHooks {
	return connHooks{
		// Reload in a goroutine: the notification arrives on the session's read
		// loop, which the reload's own requests need.
		listChanged: func() { go manager.refresh(name) },
		resourceUpdated: func(uri string) {
			if manager.hooks.ResourceUpdated != nil {
				manager.hooks.ResourceUpdated(name, uri)
			}
		},
	}
}

// afterConnect runs once per new connection: it publishes the server's catalog
// and restores subscriptions lost with a previous connection.
func (manager *Manager) afterConnect(name string, down *Downstream) {
	manager.publish(name, down)
	manager.recordInstructions(name, down)

	if down.session == nil {
		return
	}

	manager.subsLock.Lock()
	uris := slices.Collect(maps.Keys(manager.subs[name]))
	manager.subsLock.Unlock()

	for _, uri := range uris {
		if err := down.session.Subscribe(context.Background(), &mcp.SubscribeParams{URI: uri}); err != nil {
			log.Printf("restoring subscription to %q on %q: %v", uri, name, err)
		}
	}
}

func (manager *Manager) publish(name string, down *Downstream) {
	if manager.hooks.CatalogChanged != nil {
		manager.hooks.CatalogChanged(name, Catalog{Resources: down.resources, Templates: down.templates, Prompts: down.prompts})
	}
}

// refresh reloads the lists of an already-connected server after it reported a
// change. A server that isn't connected is left alone: it loads fresh on
// connect, so lazy servers cost nothing here.
func (manager *Manager) refresh(name string) {
	manager.refreshLock.Lock()
	defer manager.refreshLock.Unlock()

	manager.lock.RLock()
	down, ok := manager.sessions[name]
	srv := manager.config.Servers[name]
	manager.lock.RUnlock()
	if !ok || down.session == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), srv.Timeout.orDefault())
	defer cancel()

	fresh, err := load(ctx, name, down.session)
	if err != nil {
		log.Printf("refreshing %q: %v", name, err)
		return
	}

	manager.lock.Lock()
	current := manager.sessions[name] == down
	if current {
		manager.sessions[name] = fresh
	}
	manager.lock.Unlock()

	if current {
		manager.publish(name, fresh)
	}
}

// ReadResource reads a downstream resource, connecting the server if needed.
// Templates are expanded by the caller; the downstream server validates the
// resulting URI.
func (manager *Manager) ReadResource(ctx context.Context, server string, params *mcp.ReadResourceParams) (*mcp.ReadResourceResult, error) {
	down, err := manager.ensure(server)
	if err != nil {
		return nil, err
	}

	return down.session.ReadResource(ctx, params)
}

// GetPrompt renders a downstream prompt.
func (manager *Manager) GetPrompt(ctx context.Context, server string, params *mcp.GetPromptParams) (*mcp.GetPromptResult, error) {
	down, err := manager.ensure(server)
	if err != nil {
		return nil, err
	}

	return down.session.GetPrompt(ctx, params)
}

// Complete asks a downstream server to complete a prompt or resource template
// argument.
func (manager *Manager) Complete(ctx context.Context, server string, params *mcp.CompleteParams) (*mcp.CompleteResult, error) {
	down, err := manager.ensure(server)
	if err != nil {
		return nil, err
	}

	return down.session.Complete(ctx, params)
}

// Subscribe asks a downstream server to report changes to a resource. Updates
// arrive through Hooks.ResourceUpdated.
func (manager *Manager) Subscribe(ctx context.Context, server, uri string) error {
	down, err := manager.ensure(server)
	if err != nil {
		return err
	}
	if !down.canSubscribe {
		return fmt.Errorf("server %q does not support resource subscriptions", server)
	}

	if err := down.session.Subscribe(ctx, &mcp.SubscribeParams{URI: uri}); err != nil {
		return err
	}

	manager.subsLock.Lock()
	defer manager.subsLock.Unlock()
	if manager.subs[server] == nil {
		manager.subs[server] = make(map[string]struct{})
	}
	manager.subs[server][uri] = struct{}{}
	return nil
}

// Unsubscribe stops a subscription. It never connects a server: one that isn't
// connected holds no subscription.
func (manager *Manager) Unsubscribe(ctx context.Context, server, uri string) error {
	manager.subsLock.Lock()
	delete(manager.subs[server], uri)
	manager.subsLock.Unlock()

	manager.lock.RLock()
	down, ok := manager.sessions[server]
	manager.lock.RUnlock()
	if !ok || down.session == nil {
		return nil
	}

	return down.session.Unsubscribe(ctx, &mcp.UnsubscribeParams{URI: uri})
}

// recordInstructions saves what the server said about itself. Failures are only
// logged: the cache must never block a connection.
func (manager *Manager) recordInstructions(name string, down *Downstream) {
	if manager.instructions == nil || down.session == nil {
		return
	}

	var instructions string
	if init := down.session.InitializeResult(); init != nil {
		instructions = init.Instructions
	}

	if err := manager.instructions.Set(name, instructions); err != nil {
		log.Printf("caching instructions of %q: %v", name, err)
	}
}
