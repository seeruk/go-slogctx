// Package slogctx adds attributes from context values to slog records.
package slogctx

import (
	"context"
	"log/slog"
	"slices"
)

// Extractor returns slog attributes from a context. It returns nil when there's nothing to add.
//
// The handler calls each extractor once per record it handles, and adds the returned attributes at
// the root of the record, outside any groups opened with WithGroup. Extractors may be called from
// many goroutines at once, so they must be safe for concurrent use, and they should be cheap,
// because they run on every handled record.
type Extractor func(context.Context) []slog.Attr

// NewHandler returns a handler that adds the attributes returned by extractors to each record
// before passing it to next. Nil extractors are skipped. NewHandler panics when next is nil.
//
// Extracted attributes are always added at the root of the record. To keep them out of groups
// opened with WithGroup, the handler holds on to groups and any attributes added after them
// itself, rather than passing them to next. Attributes added before the first group are still
// passed to next's WithAttrs, but those added after a group are encoded again on every record.
func NewHandler(next slog.Handler, extractors ...Extractor) slog.Handler {
	if next == nil {
		panic("slogctx: nil handler")
	}

	return &handler{
		next:       next,
		extractors: compact(extractors),
	}
}

// Group returns an extractor that nests the attributes returned by extractors under name, leaving
// the group out when none of them return anything. Nil extractors are skipped, and Group returns
// nil when it's given no non-nil extractors. An empty name inlines the attributes, as slog does
// for groups with empty keys.
func Group(name string, extractors ...Extractor) Extractor {
	extractors = compact(extractors)
	if len(extractors) == 0 {
		return nil
	}

	return func(ctx context.Context) []slog.Attr {
		// The group goes at index 0 and its members after it, so that both share one allocation.
		var group []slog.Attr
		for _, extract := range extractors {
			members := extract(ctx)
			if len(members) == 0 {
				continue
			}

			if group == nil {
				// Room for the group, these members, and a guess of one member per other extractor.
				group = make([]slog.Attr, 1, 1+len(members)+len(extractors)-1)
			}
			group = append(group, members...)
		}

		if group == nil {
			return nil
		}

		group[0] = slog.Attr{Key: name, Value: slog.GroupValue(group[1:]...)}

		// Capping the result stops callers that append to it from overwriting the members.
		return group[:1:1]
	}
}

type handler struct {
	next       slog.Handler
	extractors []Extractor
}

func (h *handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *handler) Handle(ctx context.Context, record slog.Record) error {
	var cloned bool

	for _, extract := range h.extractors {
		attrs := extract(ctx)
		if len(attrs) == 0 {
			continue
		}

		if !cloned {
			record = record.Clone()
			cloned = true
		}

		record.AddAttrs(attrs...)
	}

	return h.next.Handle(ctx, record)
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &handler{
		next:       h.next.WithAttrs(attrs),
		extractors: h.extractors,
	}
}

func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}

	return &groupedHandler{
		next:   h,
		groups: []string{name},
		attrs:  make([][]slog.Attr, 1),
	}
}

// groupedHandler keeps configured groups and attributes itself instead of passing them to the
// next handler, so that extracted context attributes stay at the root of each record. Configured
// and record attributes are combined into a single group when the record is handled, because a
// JSON handler would otherwise emit the same group key more than once.
type groupedHandler struct {
	next   slog.Handler
	groups []string
	// attrs[i] holds the attributes added after groups[i] was opened, and before groups[i+1].
	attrs [][]slog.Attr
}

func (h *groupedHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *groupedHandler) Handle(ctx context.Context, record slog.Record) error {
	last := len(h.groups) - 1

	// Every level's attributes share one buffer, sized up front so that appending never moves
	// the attributes that earlier group values already point at.
	size := record.NumAttrs() + last
	for _, attrs := range h.attrs {
		size += len(attrs)
	}
	buffer := make([]slog.Attr, 0, size)

	buffer = append(buffer, h.attrs[last]...)
	record.Attrs(func(attr slog.Attr) bool {
		buffer = append(buffer, attr)
		return true
	})

	attr := slog.Attr{Key: h.groups[last], Value: slog.GroupValue(buffer...)}
	for index := last - 1; index >= 0; index-- {
		start := len(buffer)
		buffer = append(buffer, h.attrs[index]...)
		buffer = append(buffer, attr)
		attr = slog.Attr{Key: h.groups[index], Value: slog.GroupValue(buffer[start:]...)}
	}

	grouped := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	grouped.AddAttrs(attr)

	return h.next.Handle(ctx, grouped)
}

// WithAttrs resolves attribute values straight away, as the built-in handlers do, so that a
// slog.LogValuer is resolved once rather than on every record.
func (h *groupedHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}

	last := len(h.groups) - 1
	level := slices.Grow(slices.Clip(h.attrs[last]), len(attrs))
	for _, attr := range attrs {
		level = append(level, resolve(attr))
	}

	levels := slices.Clone(h.attrs)
	levels[last] = level

	return &groupedHandler{
		next:   h.next,
		groups: h.groups,
		attrs:  levels,
	}
}

func (h *groupedHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}

	return &groupedHandler{
		next:   h.next,
		groups: append(slices.Clip(h.groups), name),
		attrs:  append(slices.Clip(h.attrs), nil),
	}
}

func resolve(attr slog.Attr) slog.Attr {
	attr.Value = attr.Value.Resolve()
	if attr.Value.Kind() != slog.KindGroup {
		return attr
	}

	members := attr.Value.Group()
	resolved := make([]slog.Attr, len(members))
	for index, member := range members {
		resolved[index] = resolve(member)
	}
	attr.Value = slog.GroupValue(resolved...)

	return attr
}

func compact(extractors []Extractor) []Extractor {
	compacted := make([]Extractor, 0, len(extractors))
	for _, extractor := range extractors {
		if extractor != nil {
			compacted = append(compacted, extractor)
		}
	}

	return compacted
}
