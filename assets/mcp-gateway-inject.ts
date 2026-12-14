// mcp-gateway-inject teaches OpenCode how to discover tools behind the gateway
// without loading their schemas into every model request.
//
// The context hook adds a static primer and a fresh server list to the outgoing
// request. Neither is written into the session history. If mcp-gateway is
// unavailable, the primer remains and the server list is omitted.
//
// Opt-out: MCP_GATEWAY_INJECT=false|0|no suppresses both injections.

const INJECT_ENABLED = !["false", "0", "no"].includes(
  (process.env.MCP_GATEWAY_INJECT ?? "").toLowerCase(),
);

const BLOCK_OPEN = "<mcp-gateway-servers>";
const BLOCK_CLOSE = "</mcp-gateway-servers>";
// Instructions go into context every turn, so each server's are capped.
const MAX_INSTRUCTIONS_CHARS = 2048;
const SYSTEM_PRIMER = [
  "mcp-gateway is a single gateway that fronts many MCP servers. Their tools are not loaded into your",
  "context up front — you reach them on demand through the gateway.",
  `The servers available behind the gateway are injected each turn in a \`${BLOCK_OPEN}\` block (name: description).`,
  "A server that has been used before may list its own usage instructions, indented under its line.",
  "Servers expose tools, resources (readable data), resource templates and prompts. To use any of them:",
  "1. `mcp_search` with a list of keywords (not a sentence) to discover items of every kind (filter with `kind`).",
  "   Results are ranked primarily by HOW MANY of your keywords match, then by where they matched (name > description > schema).",
  "2. If a result's `matchedFields` includes \"input schema\", or you need the parameters or arguments,",
  "   call `mcp_describe` with the result's server, kind and name — search does NOT return schemas.",
  "3. Act on it: `mcp_call` runs a tool. Read a resource with your MCP resource tools using the result's `uri`",
  "   (fill in a template's placeholders first). Prompts of servers you have used also appear as commands named `server__prompt`.",
  "Do not conclude a capability is missing from an empty search — try broader or alternative keywords first.",
].join("\n");

async function renderServers(): Promise<string> {
  try {
    const result = await Bun.$`mcp-gateway servers list -o json`
      .quiet()
      .nothrow();
    if (result.exitCode !== 0) return "";

    const servers = JSON.parse(result.stdout.toString());
    if (!Array.isArray(servers) || servers.length === 0) return "";

    const lines = servers
      .filter((server: { name?: unknown }) => typeof server.name === "string")
      .flatMap(
        (server: { name: string; description?: unknown; instructions?: unknown }) => {
          const head =
            typeof server.description === "string"
              ? `- ${server.name}: ${server.description}`
              : `- ${server.name}`;
          if (typeof server.instructions !== "string" || !server.instructions.trim()) {
            return [head];
          }
          let text = server.instructions.trim();
          if (text.length > MAX_INSTRUCTIONS_CHARS) {
            text = `${text.slice(0, MAX_INSTRUCTIONS_CHARS)}… [truncated]`;
          }
          return [head, ...text.split("\n").map((line) => `    ${line}`)];
        },
      );
    return lines.length ? [BLOCK_OPEN, ...lines, BLOCK_CLOSE].join("\n") : "";
  } catch {
    return "";
  }
}

export default {
  id: "mcp-gateway-inject",
  async setup(ctx) {
    await ctx.session.hook("context", async (event) => {
      if (!INJECT_ENABLED) return;

      event.system.push({ type: "text", text: SYSTEM_PRIMER });

      const serverList = await renderServers();
      if (serverList) event.system.push({ type: "text", text: serverList });
    });
  },
};
