# go-slogctx

A `log/slog` handler that adds attributes from a `context.Context` to every record.

Things like request IDs or tenant IDs usually live in the context, and you'll want them on every log
line without having to pass them to every logging call. `slogctx` provides a handler that pulls
those values out of the context for you. The attributes are added at the top level of the record,
so they won't end up nested under groups created with `Logger.WithGroup`.

## Installation

```sh
go get github.com/seeruk/go-slogctx
```

```go
import "github.com/seeruk/go-slogctx"
```

The package is named `slogctx`. It requires Go 1.26 or later.

## Basic Usage

Write an `Extractor` for each value you want to log, then wrap your handler with
`slogctx.NewHandler`:

```go
type requestIDKey struct{}

type tenantIDKey struct{}

func requestIDAttrs(ctx context.Context) []slog.Attr {
	id, ok := ctx.Value(requestIDKey{}).(string)
	if !ok {
		return nil
	}
	return []slog.Attr{slog.String("id", id)}
}

func tenantIDAttrs(ctx context.Context) []slog.Attr {
	id, ok := ctx.Value(tenantIDKey{}).(string)
	if !ok {
		return nil
	}
	return []slog.Attr{slog.String("tenant_id", id)}
}

func main() {
	handler := slogctx.NewHandler(
		slog.NewTextHandler(os.Stdout, nil),
		slogctx.Group("request", requestIDAttrs, tenantIDAttrs),
	)
	logger := slog.New(handler)

	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-456")
	ctx = context.WithValue(ctx, tenantIDKey{}, "tenant-012")

	logger.WithGroup("meal").InfoContext(ctx, "selecting", "id", "meal-123")
	// time=2026-12-14T12:00:00.000Z level=INFO msg=selecting meal.id=meal-123 request.id=request-456 request.tenant_id=tenant-012
}
```

`slogctx.Group` nests the output of several extractors under one key, and is left out entirely if
none of them return anything.

Grouping is optional. Extractors passed straight to `slogctx.NewHandler` add their attributes at
the root of the record, and can be mixed with grouped ones:

```go
handler := slogctx.NewHandler(
	slog.NewTextHandler(os.Stdout, nil),
	tenantIDAttrs,
	slogctx.Group("request", requestIDAttrs),
)
// ... msg=selecting meal.id=meal-123 tenant_id=tenant-012 request.id=request-456
```

Make sure you use the `*Context` logging methods (e.g. `InfoContext`), otherwise there's no context
for the extractors to read from!

## Writing Extractors

The handler calls every extractor once for each record it handles, so extractors should be cheap,
and they must be safe to call from many goroutines at once. Return `nil` when the context has
nothing to add; extractors are not called at all for records below the handler's level.

Extracted attributes are added at the root of the record, next to the logger's own attributes. If
an extracted key could also be used by a logging call (e.g. `id`), the record ends up with two
attributes of the same name. Namespacing extracted attributes with `slogctx.Group`, as above, keeps
them apart.

## Using with Other Handlers

If you use a handler that converts attributes, such as the one from
[`errslog`](https://github.com/seeruk/go-errslog), put it on the outside, so that it sees the
attributes first:

```go
handler := errslog.NewHandler(
	slogctx.NewHandler(slog.NewTextHandler(os.Stdout, nil), requestIDAttrs),
)
```

Attributes added with `With` after a group are resolved straight away by `slogctx`, so on the
inside, the other handler would get the result of a `slog.LogValuer` instead of the original value.
Extracted attributes are only added once a record gets to `slogctx`, so a handler on the outside
doesn't see those, and extractors have to convert them themselves (e.g. with `errslog.Value`).

## Groups and Performance

To keep extracted attributes out of groups opened with `WithGroup`, the handler holds on to those
groups, and any attributes added after them with `With`, instead of passing them to the next
handler. Those grouped attributes are encoded again for every record, where the built-in handlers
would encode them once up front. Attributes added with `With` before any group are passed to the
next handler as usual.

## License

MIT, see [LICENSE](LICENSE).
