package slogctx_test

import (
	"context"
	"log/slog"
	"os"

	"github.com/seeruk/go-slogctx"
)

func ExampleNewHandler() {
	type requestIDKey struct{}

	requestIDAttrs := func(ctx context.Context) []slog.Attr {
		requestID, ok := ctx.Value(requestIDKey{}).(string)
		if !ok {
			return nil
		}
		return []slog.Attr{slog.String("id", requestID)}
	}

	// Leaving the time out keeps the output the same on every run.
	removeTime := func(_ []string, attr slog.Attr) slog.Attr {
		if attr.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return attr
	}

	handler := slogctx.NewHandler(
		slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{ReplaceAttr: removeTime}),
		slogctx.Group("request", requestIDAttrs),
	)
	logger := slog.New(handler)

	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-123")
	logger.InfoContext(ctx, "received")

	// Output:
	// level=INFO msg=received request.id=request-123
}

func ExampleGroup() {
	type requestIDKey struct{}
	type tenantIDKey struct{}

	requestIDAttrs := func(ctx context.Context) []slog.Attr {
		requestID, ok := ctx.Value(requestIDKey{}).(string)
		if !ok {
			return nil
		}
		return []slog.Attr{slog.String("id", requestID)}
	}

	tenantIDAttrs := func(ctx context.Context) []slog.Attr {
		tenantID, ok := ctx.Value(tenantIDKey{}).(string)
		if !ok {
			return nil
		}
		return []slog.Attr{slog.String("tenant_id", tenantID)}
	}

	// Leaving the time out keeps the output the same on every run.
	removeTime := func(_ []string, attr slog.Attr) slog.Attr {
		if attr.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return attr
	}

	handler := slogctx.NewHandler(
		slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{ReplaceAttr: removeTime}),
		slogctx.Group("request", requestIDAttrs, tenantIDAttrs),
	)
	logger := slog.New(handler)

	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-123")
	ctx = context.WithValue(ctx, tenantIDKey{}, "tenant-456")
	logger.InfoContext(ctx, "received")

	// Extractors that return nothing are skipped, and the group is left out entirely if none of
	// them return anything.
	tenantOnly := context.WithValue(context.Background(), tenantIDKey{}, "tenant-456")
	logger.InfoContext(tenantOnly, "partial")
	logger.InfoContext(context.Background(), "empty")

	// Output:
	// level=INFO msg=received request.id=request-123 request.tenant_id=tenant-456
	// level=INFO msg=partial request.tenant_id=tenant-456
	// level=INFO msg=empty
}

func ExampleNewHandler_withGroup() {
	type requestIDKey struct{}

	requestIDAttrs := func(ctx context.Context) []slog.Attr {
		requestID, ok := ctx.Value(requestIDKey{}).(string)
		if !ok {
			return nil
		}
		return []slog.Attr{slog.String("id", requestID)}
	}

	// Leaving the time out keeps the output the same on every run.
	removeTime := func(_ []string, attr slog.Attr) slog.Attr {
		if attr.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return attr
	}

	handler := slogctx.NewHandler(
		slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{ReplaceAttr: removeTime}),
		slogctx.Group("request", requestIDAttrs),
	)

	// Groups only apply to the logger's own attributes. Context attributes stay at the top level.
	logger := slog.New(handler).WithGroup("meal")

	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-123")
	logger.InfoContext(ctx, "selecting", "id", "meal-1")

	// Output:
	// level=INFO msg=selecting meal.id=meal-1 request.id=request-123
}
