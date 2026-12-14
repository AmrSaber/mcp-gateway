package proxy

import (
	"fmt"
	"strings"
)

// URIScheme prefixes every resource URI the gateway publishes. A downstream
// resource "X" on server "S" is published as "mcp-gateway://S/X".
const URIScheme = "mcp-gateway"

// GatewayURITemplate matches the gateway URI of any resource on any server,
// including servers that are not connected yet.
const GatewayURITemplate = URIScheme + "://{server}/{+uri}"

// GatewayURI maps a downstream resource URI (or URI template) to its published form.
func GatewayURI(server, uri string) string {
	return URIScheme + "://" + server + "/" + uri
}

// ParseGatewayURI is the inverse of GatewayURI.
func ParseGatewayURI(gatewayURI string) (server, uri string, err error) {
	rest, ok := strings.CutPrefix(gatewayURI, URIScheme+"://")
	if !ok {
		return "", "", fmt.Errorf("not a gateway URI: %q", gatewayURI)
	}

	server, uri, ok = strings.Cut(rest, "/")
	if !ok || server == "" || uri == "" {
		return "", "", fmt.Errorf("gateway URI must look like %s://<server>/<resource uri>: %q", URIScheme, gatewayURI)
	}

	return server, uri, nil
}
