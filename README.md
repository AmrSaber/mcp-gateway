# mcp-gateway

mcp-gateway is a single MCP server that fronts many others. It keeps their tool schemas out of the agent's context: instead of dozens of tools costing 50–70k tokens up front, the agent sees a few small meta-tools and pulls in only the definitions it actually needs, on demand. Add as many servers as you like — the context cost stays flat.

Normally every MCP server an agent connects to injects all of its tool schemas at startup, and most are irrelevant to any given session — so the more servers you add, the more context you burn, and useful servers go unconnected just to keep things lean. The gateway removes that trade-off.

## How it works

mcp-gateway runs as a single MCP server (the proxy) in front of all the others. The agent sees only these meta-tools instead of the dozens of tools, resources and prompts the fronted servers actually expose:

- `mcp_servers()` — list the fronted servers, one `name: description` per line. The starting point for discovery. The opencode plugin injects this same list every turn, so opencode agents rarely need it; other agents call it to learn what exists.
- `mcp_instructions({ server })` — the usage instructions a server sent when it connected. Agents call it once before first using a server; it connects the server if needed. Servers without instructions return a short notice.
- `mcp_search({ query, server?, kind?, limit? })` — find items by keyword. Searches **tools, resources, resource templates and prompts**; `kind` (`tool`, `resource`, `template` or `prompt`) restricts it to one, and the default is all. `query` is a required, non-empty list of keywords; an item matches if any term appears in its name, description, or input schema (prompt arguments count as schema), case-insensitive. Results are ranked **breadth-first**: by how many distinct keywords match, then by where they matched (name > description > schema). Capped at 15 by default; `limit` may be raised up to 50. Returns `{ server, kind, name, title?, uri?, description, matched, matchedFields }` — `name` is the tool or prompt name, the resource URI, or the URI template; `uri` (resources and templates) is what to read through the host's resource tools. The schema is **not** included (see `mcp_describe`).
- `mcp_describe({ server, kind, name })` — full definition of one item: a tool's input schema, a prompt's arguments, or a resource's or template's details. `kind` is required, because a tool and a prompt can share a name. Needed when a hit's `matchedFields` includes `"input schema"`: mega-tools bury real capabilities (routes, options) in parameter descriptions, which search matches on but does not return.
- `mcp_call({ server, tool, args })` — invoke a tool, returns its result.

A typical flow is `search` → `call`, or `search` → read the hit's `uri` with the host's resource tools. Insert a `describe` step when a search hit's `matchedFields` includes `"input schema"` — that signals the capability you matched is buried in a parameter description, which search doesn't return, so you fetch the full schema before acting. Most tasks skip `describe`.

Resources, templates and prompts are listed only from servers that advertise those capabilities. A server that fails to list them still connects, with its tools.

## Resources, prompts and subscriptions

These are exposed natively, so the host uses its own resource and prompt features. The gateway adds no tools for them.

- **Resources.** Every resource is addressed as `mcp-gateway://<server>/<downstream uri>`. A catch-all template, `mcp-gateway://{server}/{+uri}`, reads any resource of any fronted server, connecting that server if needed. Once a server is connected, its concrete resources and templates are also listed under the same scheme.
- **Prompts.** Prompts of connected servers are listed as `<server>__<prompt>`. A host such as opencode shows them as commands.
- **Lazy loading.** Only connected servers are listed. A server that has not been used stays disconnected and contributes nothing, so context cost stays flat.
- **Refresh.** When a connected server reports a changed tool, prompt or resource list, the gateway reloads it and sends `list_changed` to the host. Servers that aren't connected aren't touched.
- **Subscriptions.** A subscription to a gateway URI is forwarded to the downstream server, and its `resources/updated` notifications come back under the gateway URI. Subscriptions are restored if a downstream server reconnects. Whether the host acts on the notifications depends on the host.
- **Completion.** Argument completion for prompts (`<server>__<prompt>`) and resource templates is forwarded to the owning server.
- **Elicitation.** When a fronted server needs input from the user during a tool call, resource read or prompt, the gateway passes the request on to the host, so the host's own form UI answers it. Sampling and roots are not passed on.

The gateway speaks MCP protocol 2026-07-28 and falls back to earlier versions, both towards the host and towards each fronted server. Under 2026-07-28 there is no `ping`, so the gateway detects a dead fronted server from its closed connection. Subscriptions use `subscriptions/listen` streams on that version and `resources/subscribe` on older ones. A rejected subscription (a non-gateway URI, an unknown server, or a server without subscription support) is returned as a JSON-RPC error on that stream.

The MCP Events extension (`events/*`) is not supported yet: go-sdk has no API for custom notifications, which Events needs to deliver occurrences.

Server names may only contain letters, digits, `.`, `_` and `-`, because they appear in resource URIs.

The proxy spawns each fronted server as a persistent subprocess (or connects to a remote one) and proxies calls over its transport, so in-memory server state survives across calls within a session. Eager servers connect in the background at launch, so the gateway answers immediately instead of waiting on every downstream handshake.

A companion opencode plugin injects the list of fronted servers (name + description) into context each turn, so the agent knows what exists without paying for the full tool schemas. It does **not** inject the tools, resources or prompts themselves.

## Install

Homebrew (macOS/Linux):

```sh
brew install AmrSaber/tap/mcp-gateway
```

Or with Go:

```sh
go install github.com/AmrSaber/mcp-gateway@latest
```

Prebuilt binaries for each release are also on the [releases page](https://github.com/AmrSaber/mcp-gateway/releases).

## Configuration: `mcp-gateway.json`

Lives in the config dir — `$OPENCODE_CONFIG_DIR` if set, else `$XDG_CONFIG_HOME`, else `~/.config` — as `mcp-gateway.jsonc` (preferred) or `mcp-gateway.json`.

```jsonc
{
  "servers": {
    // Local (stdio subprocess). Secrets pulled at connect time via {cmd:...}.
    "issues-mcp": {
      "description": "Issue tracker: issues, comments, labels, milestones",
      "spawn": "eager",
      "timeout": "30s",
      "enabled": true,
      "server": {
        "command": ["issues-mcp-server"],
        "environment": { "API_TOKEN": "{cmd:kv get issues:token}" }
      }
    },
    // Minimal local server: only command + description are required.
    "docs-mcp": {
      "description": "Docs and knowledge base: search, read pages",
      "server": { "command": ["docs-mcp-server"] }
    },
    // Remote (streamable HTTP) with a static bearer header.
    "sentry": {
      "description": "Sentry: issues, projects, error events",
      "server": {
        "url": "https://mcp.sentry.dev/mcp",
        "headers": { "Authorization": "Bearer {cmd:kv get sentry:token}" }
      }
    },
    // Remote with pre-registered OAuth client credentials, resolved from env.
    "api": {
      "description": "Example API: read/write records",
      "server": {
        "url": "https://api.example.com/mcp",
        "oauth": { "clientId": "{env:API_CLIENT_ID}", "clientSecret": "{cmd:kv get api:secret}" }
      }
    }
  }
}
```

Each server has operational **settings** at the top level and a nested **`server`** transport block. The transport kind is inferred from the block: `command` ⇒ local (stdio subprocess), `url` ⇒ remote (streamable HTTP). Exactly one of the two must be set.

### Settings

| Field | Required | Default | Meaning |
|-------|----------|---------|---------|
| `description` | yes | — | shown in `servers list`, plugin injection, and search |
| `spawn` | no | `lazy` | `eager` (connect in the background at launch) or `lazy` (connect on first use). Either way the gateway starts serving immediately. |
| `timeout` | no | `30s` | connect timeout: Go duration (`1h30m12s`) or a bare number of seconds |
| `enabled` | no | `true` | `false` skips the server entirely. Also takes a condition (see [Conditional enabling](#conditional-enabling)) |
| `server` | yes | — | the transport (see below) |

### Conditional enabling

Set `enabled` to a condition to decide at runtime whether to load a server:

```jsonc
"enabled": "{env:API_TOKEN}"         // enabled if API_TOKEN is set and not empty
"enabled": "{cmd:command -v docker}" // enabled if the command exits with code 0
```

- The whole value must be a single condition.
- `{cmd:...}` runs via `sh -c`, and its output is ignored. A command that runs longer than the server's `timeout` disables the server.
- Conditions see the gateway's environment, not the server's `environment` map.
- Results are never cached. A condition runs every time the gateway checks the server: on list, search and each use. The OpenCode plugin lists servers on every turn, so keep commands fast.
- A connected server that becomes disabled stays running, but the gateway rejects calls to it. Its resources and prompts can still appear in the host's lists.

### Transport (`server`) — local

| Field | Required | Default | Meaning |
|-------|----------|---------|---------|
| `command` | yes | — | argv to spawn the server (local stdio) |
| `environment` | no | — | env vars added on top of the inherited environment |

### Transport (`server`) — remote

| Field | Required | Default | Meaning |
|-------|----------|---------|---------|
| `url` | yes | — | streamable-HTTP endpoint of the remote server |
| `headers` | no | — | headers sent on every request (e.g. a bearer token) |
| `oauth` | no | — | pre-registered OAuth client credentials: `{ "clientId": ..., "clientSecret": ... }` |
| `environment` | no | — | env vars used to resolve `{env:...}` and run `{cmd:...}` (see below) |

OAuth uses the client-credentials grant (service-to-service, no user interaction); the token endpoint and scopes are discovered from server metadata. For API-key servers, prefer `headers`. The interactive (browser) authorization-code flow is not implemented yet — see future work.

### Secret interpolation

Rather than hard-coding secrets, any author-supplied string — `command` args, `environment` values, `headers`, and `oauth` credentials — may contain directives resolved **at connect time**:

- `{env:NAME}` — replaced with `NAME` from the resolution environment. An unset `NAME` is an error.
- `{cmd:...}` — the body is run via `sh -c` and replaced with its trimmed stdout. A non-zero exit is an error.

The resolution environment is the process environment with the server's `environment` map layered on top (**the map wins** on conflict), so `{env:X}` resolves from the map even when `X` is not in the ambient process env. Resolution is two-phase: `environment` values are resolved first (against the process env), then the resolved map feeds everything else — so a header can reference an `environment` value that is itself computed by a `{cmd:...}`.

mcp-gateway never learns about any specific secret store — the author supplies the command, as in the `{cmd:kv get ...}` and `{env:...}` directives in the config example above.

## CLI

```
mcp-gateway agent mcp                     # run the proxy (stdio) — this is the opencode mcp entry
mcp-gateway agent plugin <agent> [--path] # print or write the plugin for an agent (e.g. opencode)
mcp-gateway agent setup <agent>           # install the plugin into the agent's config dir
mcp-gateway servers list [-o yaml|json]   # list fronted servers (yaml default; json for the plugin)
```

## opencode wiring

Add the proxy to `opencode.json` and remove the now-fronted servers from its `mcp` block:

```jsonc
"mcp": {
  "servers": {
    "mcp-gateway": {
      "type": "local",
      "command": ["mcp-gateway", "agent", "mcp"],
      "codemode": false
    }
  }
}
```

`codemode: false` preserves the direct `mcp_*` meta-tools. Then run `mcp-gateway agent setup opencode` to install the injection plugin.
