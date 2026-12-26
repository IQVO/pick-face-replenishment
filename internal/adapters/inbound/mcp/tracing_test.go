package mcp

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
)

// Every registered tool is spanned by name; a client-chosen name is not.
func TestToolCallSpans(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })

	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := NewServer(Deps{}).Connect(ctx, serverT, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if !tracedTools[tool.Name] {
			t.Errorf("tool %s is not in tracedTools", tool.Name)
		}
	}
	if len(tools.Tools) != len(tracedTools) {
		t.Errorf("tools = %d, tracedTools = %d", len(tools.Tools), len(tracedTools))
	}
	// A wrongly typed argument fails in the SDK, before any handler.
	_, _ = session.CallTool(ctx, &mcp.CallToolParams{Name: "get_policy", Arguments: map[string]any{"site_id": 7}})
	_, _ = session.CallTool(ctx, &mcp.CallToolParams{Name: "client-chosen"})

	spans := rec.Ended()
	if len(spans) != 2 || spans[0].Name() != "mcp.tool get_policy" || spans[1].Name() != "mcp.tool unknown" {
		t.Fatalf("spans = %v", spans)
	}
	for _, s := range spans {
		if s.Status().Code != codes.Error || s.Status().Description != "mcp call failed" {
			t.Errorf("%s status = %v", s.Name(), s.Status())
		}
	}
}
