package mcp

import (
	"fmt"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestResourceContent(t *testing.T) {
	cases := []struct {
		name     string
		contents *mcp.ResourceContents
		want     string
	}{
		{"text", &mcp.ResourceContents{Text: "hi"}, "*mcp.TextContent"},
		{"image", &mcp.ResourceContents{Blob: []byte{1}, MIMEType: "image/png"}, "*mcp.ImageContent"},
		{"audio", &mcp.ResourceContents{Blob: []byte{1}, MIMEType: "audio/mpeg"}, "*mcp.AudioContent"},
		{"other blob", &mcp.ResourceContents{Blob: []byte{1}, MIMEType: "application/pdf"}, "*mcp.EmbeddedResource"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := fmt.Sprintf("%T", resourceContent(c.contents)); got != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}
