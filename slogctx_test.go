package slogctx_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/slogtest"
	"time"

	"github.com/seeruk/go-slogctx"
	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
)

type requestIDKey struct{}

func TestHandlerAddsExtractedAttrs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		ctx  context.Context
		want string
	}{
		{
			name: "adds attributes the extractor returns",
			ctx:  context.WithValue(context.Background(), requestIDKey{}, "request-123"),
			want: "level=INFO msg=received request.id=request-123",
		},
		{
			name: "adds nothing when the extractor returns nothing",
			ctx:  context.Background(),
			want: "level=INFO msg=received",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			logger := newLogger(&output, requestExtractor())

			logger.InfoContext(tt.ctx, "received")

			test.EqOp(t, tt.want, strings.TrimSpace(output.String()))
		})
	}
}

func TestHandlerLeavesCallersRecordUnchanged(t *testing.T) {
	t.Parallel()

	// Five attributes fill the record's inline storage, and adding three more one at a time leaves
	// spare capacity in its overflow slice, which a copy of the record would share.
	record := slog.NewRecord(time.Now(), slog.LevelInfo, "received", 0)
	record.AddAttrs(
		slog.Int("a", 1), slog.Int("b", 2), slog.Int("c", 3), slog.Int("d", 4), slog.Int("e", 5),
	)
	record.AddAttrs(slog.Int("f", 6))
	record.AddAttrs(slog.Int("g", 7))
	record.AddAttrs(slog.Int("h", 8))

	extractor := func(context.Context) []slog.Attr {
		return []slog.Attr{slog.String("request_id", "request-123")}
	}
	handler := slogctx.NewHandler(slog.DiscardHandler, extractor)
	must.NoError(t, handler.Handle(context.Background(), record))

	// slog adds a "!BUG" attribute here if the handler wrote into the shared overflow slice.
	record.AddAttrs(slog.Int("i", 9))

	var keys []string
	record.Attrs(func(attr slog.Attr) bool {
		keys = append(keys, attr.Key)
		return true
	})
	test.Eq(t, []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}, keys)
	test.EqOp(t, 9, record.NumAttrs())
}

func TestHandlerKeepsContextAttrsAtRoot(t *testing.T) {
	t.Parallel()

	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-123")

	tests := []struct {
		name      string
		configure func(*slog.Logger) *slog.Logger
		attrs     []any
		want      string
	}{
		{
			name: "after With attributes",
			configure: func(logger *slog.Logger) *slog.Logger {
				return logger.With(slog.String("component", "api"))
			},
			want: "level=INFO msg=received component=api request.id=request-123",
		},
		{
			name: "outside a group",
			configure: func(logger *slog.Logger) *slog.Logger {
				return logger.WithGroup("operation").With(slog.String("name", "find"))
			},
			attrs: []any{slog.String("meal_id", "meal-123")},
			want: "level=INFO msg=received " +
				"operation.name=find operation.meal_id=meal-123 " +
				"request.id=request-123",
		},
		{
			name: "outside nested groups",
			configure: func(logger *slog.Logger) *slog.Logger {
				return logger.WithGroup("operation").WithGroup("database")
			},
			attrs: []any{slog.String("table", "meals")},
			want: "level=INFO msg=received " +
				"operation.database.table=meals request.id=request-123",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			logger := tt.configure(newLogger(&output, requestExtractor()))

			logger.InfoContext(ctx, "received", tt.attrs...)

			test.EqOp(t, tt.want, strings.TrimSpace(output.String()))
		})
	}
}

func TestGroupedHandlerWritesOneJSONObjectPerGroup(t *testing.T) {
	t.Parallel()

	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-123")

	tests := []struct {
		name      string
		configure func(*slog.Logger) *slog.Logger
		attrs     []any
		want      string
	}{
		{
			name: "group attributes share one object",
			configure: func(logger *slog.Logger) *slog.Logger {
				return logger.WithGroup("operation").With(slog.String("name", "find"))
			},
			attrs: []any{slog.String("meal_id", "meal-123")},
			want: `{"level":"INFO","msg":"received",` +
				`"operation":{"name":"find","meal_id":"meal-123"},` +
				`"request":{"id":"request-123"}}`,
		},
		{
			name: "nested group attributes share one object per level",
			configure: func(logger *slog.Logger) *slog.Logger {
				return logger.
					With(slog.String("component", "api")).
					WithGroup("operation").With(slog.String("name", "find")).
					WithGroup("database").With(slog.String("table", "meals"))
			},
			attrs: []any{slog.Int("rows", 2)},
			want: `{"level":"INFO","msg":"received","component":"api",` +
				`"operation":{"name":"find","database":{"table":"meals","rows":2}},` +
				`"request":{"id":"request-123"}}`,
		},
		{
			name: "configured attributes without record attributes",
			configure: func(logger *slog.Logger) *slog.Logger {
				return logger.WithGroup("operation").With(slog.String("name", "find"))
			},
			want: `{"level":"INFO","msg":"received",` +
				`"operation":{"name":"find"},` +
				`"request":{"id":"request-123"}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			logger := tt.configure(newJSONLogger(&output, requestExtractor()))

			logger.InfoContext(ctx, "received", tt.attrs...)

			test.EqOp(t, tt.want, strings.TrimSpace(output.String()))
		})
	}
}

func TestHandlerIgnoresEmptyGroupName(t *testing.T) {
	t.Parallel()

	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-123")

	tests := []struct {
		name      string
		configure func(slog.Handler) slog.Handler
		want      string
	}{
		{
			name: "root handler",
			configure: func(handler slog.Handler) slog.Handler {
				return handler.WithGroup("")
			},
			want: "level=INFO msg=received table=meals request.id=request-123",
		},
		{
			name: "grouped handler",
			configure: func(handler slog.Handler) slog.Handler {
				return handler.WithGroup("operation").WithGroup("")
			},
			want: "level=INFO msg=received operation.table=meals request.id=request-123",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			handler := slogctx.NewHandler(newTextHandler(&output, nil), requestExtractor())
			logger := slog.New(tt.configure(handler))

			logger.InfoContext(ctx, "received", slog.String("table", "meals"))

			test.EqOp(t, tt.want, strings.TrimSpace(output.String()))
		})
	}
}

func TestHandlerSkipsExtractorsWhenLevelDisabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		configure func(*slog.Logger) *slog.Logger
	}{
		{
			name:      "root logger",
			configure: func(logger *slog.Logger) *slog.Logger { return logger },
		},
		{
			name: "grouped logger",
			configure: func(logger *slog.Logger) *slog.Logger {
				return logger.WithGroup("operation").With(slog.String("name", "find"))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			extractor := func(context.Context) []slog.Attr {
				calls++
				return []slog.Attr{slog.String("request_id", "request-123")}
			}

			var output bytes.Buffer
			next := newTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelInfo})
			logger := tt.configure(slog.New(slogctx.NewHandler(next, extractor)))

			logger.DebugContext(context.Background(), "ignored")

			test.Zero(t, calls)
			test.Zero(t, output.Len())
		})
	}
}

func TestGroupedHandlerKeepsRecordSource(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	next := slog.NewJSONHandler(&output, &slog.HandlerOptions{AddSource: true})
	logger := slog.New(slogctx.NewHandler(next, requestExtractor())).WithGroup("operation")

	_, file, line, _ := runtime.Caller(0)
	logger.InfoContext(context.Background(), "received")

	var entry struct {
		Source slog.Source `json:"source"`
	}
	must.NoError(t, json.Unmarshal(output.Bytes(), &entry))

	test.EqOp(t, file, entry.Source.File)
	test.EqOp(t, line+1, entry.Source.Line)
	test.StrHasSuffix(t, ".TestGroupedHandlerKeepsRecordSource", entry.Source.Function)
}

type countingValuer struct {
	calls atomic.Int64
}

func (v *countingValuer) LogValue() slog.Value {
	v.calls.Add(1)
	return slog.StringValue("resolved")
}

func TestGroupedHandlerResolvesWithAttrsOnce(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		attr func(*countingValuer) slog.Attr
		want string
	}{
		{
			name: "top-level value",
			attr: func(valuer *countingValuer) slog.Attr {
				return slog.Any("lazy", valuer)
			},
			want: "level=INFO msg=received operation.lazy=resolved",
		},
		{
			name: "value nested in a group",
			attr: func(valuer *countingValuer) slog.Attr {
				return slog.Group("nested", slog.Any("lazy", valuer))
			},
			want: "level=INFO msg=received operation.nested.lazy=resolved",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			valuer := &countingValuer{}

			var output bytes.Buffer
			logger := newLogger(&output).WithGroup("operation").With(tt.attr(valuer))

			logger.InfoContext(context.Background(), "received")
			logger.InfoContext(context.Background(), "received")

			test.EqOp(t, 1, valuer.calls.Load())
			test.EqOp(t, tt.want+"\n"+tt.want, strings.TrimSpace(output.String()))
		})
	}
}

func TestHandlerIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()

	const goroutines = 16

	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-123")

	var output bytes.Buffer
	shared := newLogger(&output, requestExtractor()).
		WithGroup("operation").
		With(slog.String("name", "find"))

	var wg sync.WaitGroup
	for index := range goroutines {
		wg.Go(func() {
			logger := shared.WithGroup("database").With(slog.Int("worker", index))
			logger.InfoContext(ctx, "received", slog.String("table", "meals"))
		})
	}
	wg.Wait()

	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	must.SliceLen(t, goroutines, lines)
	for index := range goroutines {
		want := fmt.Sprintf("level=INFO msg=received operation.name=find "+
			"operation.database.worker=%d operation.database.table=meals request.id=request-123",
			index)
		test.SliceContains(t, lines, want)
	}
}

func TestLoggersDerivedFromOneGroupedLoggerStayIndependent(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer

	// Adding groups and attributes one at a time leaves spare capacity in the handler's slices,
	// which derived loggers would share if the handler didn't copy them.
	parent := newLogger(&output).
		WithGroup("a").With("a1", 1).
		WithGroup("b").With("b1", 1).
		WithGroup("c").With("c1", 1).With("c2", 2).With("c3", 3)

	firstGroup := parent.WithGroup("first")
	secondGroup := parent.WithGroup("second")
	firstAttrs := parent.With("sibling", "first")
	secondAttrs := parent.With("sibling", "second")

	for _, logger := range []*slog.Logger{parent, firstGroup, secondGroup, firstAttrs, secondAttrs} {
		logger.Info("received", "id", 1)
	}

	const parentAttrs = "level=INFO msg=received a.a1=1 a.b.b1=1 a.b.c.c1=1 a.b.c.c2=2 a.b.c.c3=3"
	want := []string{
		parentAttrs + " a.b.c.id=1",
		parentAttrs + " a.b.c.first.id=1",
		parentAttrs + " a.b.c.second.id=1",
		parentAttrs + " a.b.c.sibling=first a.b.c.id=1",
		parentAttrs + " a.b.c.sibling=second a.b.c.id=1",
	}
	test.Eq(t, want, strings.Split(strings.TrimSpace(output.String()), "\n"))
}

func TestHandlerConformsToSlogtest(t *testing.T) {
	t.Parallel()

	// slogtest checks exact output, so the extractors must not add anything for its contexts.
	tests := []struct {
		name       string
		extractors []slogctx.Extractor
	}{
		{name: "without extractors"},
		{name: "with an extractor that adds nothing", extractors: []slogctx.Extractor{
			requestExtractor(),
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			newHandler := func(*testing.T) slog.Handler {
				output.Reset()
				return slogctx.NewHandler(slog.NewJSONHandler(&output, nil), tt.extractors...)
			}
			result := func(t *testing.T) map[string]any {
				t.Helper()

				var entry map[string]any
				must.NoError(t, json.Unmarshal(output.Bytes(), &entry))
				return entry
			}

			slogtest.Run(t, newHandler, result)
		})
	}
}

func TestNewHandlerPanicsOnNilHandler(t *testing.T) {
	t.Parallel()

	test.Panic(t, func() {
		slogctx.NewHandler(nil)
	})
}

func TestNewHandlerIgnoresNilExtractors(t *testing.T) {
	t.Parallel()

	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-123")

	var output bytes.Buffer
	logger := newLogger(&output, nil, requestExtractor(), nil)

	logger.InfoContext(ctx, "received")

	test.EqOp(t, "level=INFO msg=received request.id=request-123",
		strings.TrimSpace(output.String()))
}

func TestGroup(t *testing.T) {
	t.Parallel()

	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-123")
	tenantExtractor := func(context.Context) []slog.Attr {
		return []slog.Attr{slog.String("tenant_id", "tenant-456")}
	}

	t.Run("nests attributes from non-nil extractors under name", func(t *testing.T) {
		var output bytes.Buffer
		logger := newLogger(&output, slogctx.Group(
			"request", requestIDExtractor(), nil, tenantExtractor,
		))

		logger.InfoContext(ctx, "received")

		want := "level=INFO msg=received request.id=request-123 request.tenant_id=tenant-456"
		test.EqOp(t, want, strings.TrimSpace(output.String()))
	})

	t.Run("inlines attributes when name is empty", func(t *testing.T) {
		var output bytes.Buffer
		logger := newLogger(&output, slogctx.Group("", requestIDExtractor(), tenantExtractor))

		logger.InfoContext(ctx, "received")

		want := "level=INFO msg=received id=request-123 tenant_id=tenant-456"
		test.EqOp(t, want, strings.TrimSpace(output.String()))
	})

	t.Run("omits the group when extractors return nothing", func(t *testing.T) {
		var output bytes.Buffer
		logger := newLogger(&output, slogctx.Group("request", requestIDExtractor()))

		logger.InfoContext(context.Background(), "received")

		test.EqOp(t, "level=INFO msg=received", strings.TrimSpace(output.String()))
	})

	t.Run("result can be appended to without changing the group", func(t *testing.T) {
		attrs := slogctx.Group("request", requestIDExtractor(), tenantExtractor)(ctx)
		_ = append(attrs, slog.String("extra", "overwritten"))

		want := []slog.Attr{
			slog.String("id", "request-123"),
			slog.String("tenant_id", "tenant-456"),
		}
		must.SliceLen(t, 1, attrs)
		test.SliceEqFunc(t, want, attrs[0].Value.Group(), slog.Attr.Equal)
	})

	t.Run("returns nil without non-nil extractors", func(t *testing.T) {
		test.Nil(t, slogctx.Group("request"))
		test.Nil(t, slogctx.Group("request", nil))
	})
}

func requestExtractor() slogctx.Extractor {
	return slogctx.Group("request", requestIDExtractor())
}

func requestIDExtractor() slogctx.Extractor {
	return func(ctx context.Context) []slog.Attr {
		requestID, ok := ctx.Value(requestIDKey{}).(string)
		if !ok {
			return nil
		}

		return []slog.Attr{slog.String("id", requestID)}
	}
}

func newLogger(output *bytes.Buffer, extractors ...slogctx.Extractor) *slog.Logger {
	return slog.New(slogctx.NewHandler(newTextHandler(output, nil), extractors...))
}

func newJSONLogger(output *bytes.Buffer, extractors ...slogctx.Extractor) *slog.Logger {
	next := slog.NewJSONHandler(output, &slog.HandlerOptions{ReplaceAttr: removeTime})
	return slog.New(slogctx.NewHandler(next, extractors...))
}

func newTextHandler(output *bytes.Buffer, options *slog.HandlerOptions) slog.Handler {
	if options == nil {
		options = &slog.HandlerOptions{}
	}
	options.ReplaceAttr = removeTime

	return slog.NewTextHandler(output, options)
}

func removeTime(_ []string, attr slog.Attr) slog.Attr {
	if attr.Key == slog.TimeKey {
		return slog.Attr{}
	}

	return attr
}

func BenchmarkHandlerHandleWithGroupExtractor(b *testing.B) {
	ctx := context.WithValue(context.Background(), requestIDKey{}, "request-123")
	tenantExtractor := func(context.Context) []slog.Attr {
		return []slog.Attr{slog.String("tenant_id", "tenant-456")}
	}
	handler := slogctx.NewHandler(
		slog.NewTextHandler(io.Discard, nil),
		slogctx.Group("request", requestIDExtractor(), tenantExtractor),
	)
	record := slog.NewRecord(time.Now(), slog.LevelInfo, "received", 0)

	b.ReportAllocs()
	for b.Loop() {
		if err := handler.Handle(ctx, record); err != nil {
			b.Fatal(err)
		}
	}
}
