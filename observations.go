package mail

import (
	"context"
	"runtime/debug"
	"time"

	"github.com/go-hypercube/go-hypercube/event"
)

// SendEvent is detached synchronous submission metadata. Content capture is opt-in.
type SendEvent struct {
	// Operation joins submission start and outcome.
	event.Operation
	// Recipients counts intended recipients without retaining addresses.
	Recipients int
	// Subject, Text and HTML are explicitly enabled, bounded previews; empty by default.
	Subject, Text, HTML string
	// Truncated indicates an omitted oversized content preview.
	Truncated bool
}

// bounded omits oversized previews rather than retaining a potentially unsafe prefix.
func bounded(value string) string {
	if len(value) > 8192 {
		return ""
	}
	return value
}

// beginSend observes one invocation without changing its results or ownership.
func (s *Service) beginSend(ctx context.Context, m Message) (context.Context, func(*error)) {
	if s.options.Events == nil {
		return ctx, func(*error) {}
	}
	ctx = event.StartActivity(ctx)
	a := event.ActivityFrom(ctx)
	started := time.Now()
	e := SendEvent{Operation: event.Operation{ID: a.ID, Action: "send", Status: event.Started}}
	e.Recipients = len(m.To) + len(m.Cc) + len(m.Bcc)
	if s.options.CaptureContent {
		e.Subject = bounded(m.Subject)
		e.Text = bounded(m.Text)
		e.HTML = bounded(m.HTML)
		e.Truncated = len(m.Subject) > 8192 || len(m.Text) > 8192 || len(m.HTML) > 8192
	}
	publish := func() { _ = s.options.Events.Publish(ctx, e) }
	publish()
	return ctx, func(result *error) {
		e.Status = event.Completed
		e.Duration = time.Since(started)
		if value := recover(); value != nil {
			e.Status = event.Failed
			e.Error = "mail submission panicked"
			e.Stack = string(debug.Stack())
			publish()
			panic(value)
		}
		if *result != nil {
			e.Status = event.Failed
			e.Error = (*result).Error()
		}
		publish()
	}
}
