package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

const tracerName = "github.com/claudioed/pick-face-replenishment/internal/adapters/inbound/mcp"

// tracedTools bounds the tool names that reach a span: any other name is
// client-chosen text and reports as "unknown".
var tracedTools = map[string]bool{
	"list_policies": true, "get_policy": true, "list_pick_faces": true,
	"list_replenishments": true, "get_replenishment": true,
}

// traceCalls spans every tool call and resource read, including the ones the
// SDK refuses before a handler runs. A failure is recorded without its text,
// which can quote the caller's arguments.
func traceCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		var name string
		var attrs []attribute.KeyValue
		switch method {
		case "tools/call":
			tool := "unknown"
			if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && tracedTools[p.Name] {
				tool = p.Name
			}
			name, attrs = "mcp.tool "+tool, []attribute.KeyValue{attribute.String("mcp.tool", tool)}
		case "resources/read":
			name = "mcp.resource read"
		default:
			return next(ctx, method, req)
		}
		ctx, span := otel.Tracer(tracerName).Start(ctx, name)
		defer span.End()
		span.SetAttributes(attrs...)
		res, err := next(ctx, method, req)
		if tool, ok := res.(*mcp.CallToolResult); err != nil || (ok && tool != nil && tool.IsError) {
			span.SetStatus(codes.Error, "mcp call failed")
		}
		return res, err
	}
}
