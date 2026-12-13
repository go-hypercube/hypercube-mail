// Package mailtest provides explicit message retention for application tests.
package mailtest

import (
	"context"
	"slices"
	"sync"

	mail "github.com/go-hypercube/hypercube-mail"
)

// Recorder is a concurrency-safe transport retaining independent message copies.
// Its zero value is ready to use. Unlike production transports, it retains content.
type Recorder struct {
	// mu guards messages.
	mu sync.Mutex
	// messages owns successful sends until Reset.
	messages []mail.Message
}

// NewRecorder constructs an empty recorder.
func NewRecorder() *Recorder { return &Recorder{} }

// Send validates and records m unless ctx is already canceled.
func (r *Recorder) Send(ctx context.Context, m mail.Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	r.messages = append(r.messages, clone(m))
	return nil
}

// Messages returns independent copies of recorded messages in recording order.
func (r *Recorder) Messages() []mail.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]mail.Message, len(r.messages))
	for i, m := range r.messages {
		result[i] = clone(m)
	}
	return result
}

// Reset releases all recorded content.
func (r *Recorder) Reset() { r.mu.Lock(); defer r.mu.Unlock(); r.messages = nil }

// clone isolates every mutable collection and attachment payload.
func clone(m mail.Message) mail.Message {
	m.To, m.Cc, m.Bcc, m.ReplyTo = slices.Clone(m.To), slices.Clone(m.Cc), slices.Clone(m.Bcc), slices.Clone(m.ReplyTo)
	if m.Headers != nil {
		h := make(map[string][]string, len(m.Headers))
		for k, values := range m.Headers {
			h[k] = slices.Clone(values)
		}
		m.Headers = h
	}
	m.Attachments = slices.Clone(m.Attachments)
	for i := range m.Attachments {
		m.Attachments[i].Data = slices.Clone(m.Attachments[i].Data)
	}
	return m
}
