package mail

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/go-hypercube/go-hypercube/observe"

	"github.com/go-hypercube/go-hypercube/event"

	"github.com/go-hypercube/go-hypercube/i18n"
)

// Options configures a synchronous service. Injected resources remain caller-owned.
type Options struct {
	// Instrumentation receives value-only operation telemetry; nil disables standalone observation.
	Instrumentation observe.Instrumentation
	// Events publishes safe metadata; plugins inherit their application event scope.
	Events *event.Client
	// CaptureContent explicitly enables bounded mail/SMS content event previews.
	CaptureContent bool
	// Transport submits completed messages and must be concurrency safe.
	Transport Transport
	// From supplies a sender only when the message sender is entirely unset.
	From Address
	// Renderer handles templates; nil selects the bundled template renderer.
	Renderer Renderer
	// Translator overrides context translators; nil uses context/default translation.
	Translator *i18n.Translator
	// Timeout bounds Send and Render; zero selects ten seconds.
	Timeout time.Duration
}

// Service supplies synchronous rendering and delivery without owning workers.
type Service struct {
	// options is immutable after construction.
	options Options
}

// DefaultOptions supplies a finite default timeout; callers must set Transport.
func DefaultOptions() Options { return Options{Timeout: 10 * time.Second} }

// NewService validates dependencies without connecting or acquiring background work.
func NewService(o Options) (*Service, error) {
	if nilValue(o.Transport) || o.Timeout < 0 || o.From != (Address{}) && !validAddress(o.From) {
		return nil, fmt.Errorf("%w: transport, default sender, or timeout", ErrInvalidOptions)
	}
	if o.Renderer != nil && nilValue(o.Renderer) {
		return nil, fmt.Errorf("%w: renderer", ErrInvalidOptions)
	}
	if o.Timeout == 0 {
		o.Timeout = 10 * time.Second
	}
	if o.Renderer == nil {
		r, err := NewTemplateRenderer(TemplateOptions{})
		if err != nil {
			return nil, err
		}
		o.Renderer = r
	}
	return &Service{options: o}, nil
}

// Send validates and submits m in the calling goroutine. It does not mutate m.
func (s *Service) Send(ctx context.Context, m Message) (err error) {
	ctx, telemetryFinish := s.beginTelemetry(ctx, "Send")
	defer telemetryFinish(&err, nil)

	ctx, finish := s.beginSend(ctx, m)
	defer finish(&err)
	ctx, cancel := context.WithTimeout(ctx, s.options.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.From == (Address{}) {
		m.From = s.options.From
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if err := s.options.Transport.Send(ctx, m); err != nil {
		return fmt.Errorf("mail send: %w", err)
	}
	return nil
}

// Render prepares complete content using the configured or context translator.
// Combine the result with message addressing and attachments before calling Send.
func (s *Service) Render(ctx context.Context, request Template) (telemetryResult0 Content, telemetryResult1 error) {
	ctx, telemetryFinish := s.beginTelemetry(ctx, "Render")
	defer telemetryFinish(&telemetryResult1, nil)

	ctx, cancel := context.WithTimeout(ctx, s.options.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Content{}, err
	}
	if s.options.Translator != nil {
		ctx = i18n.WithTranslator(ctx, s.options.Translator)
	}
	return s.options.Renderer.Render(ctx, request)
}

// nilValue recognizes typed nil dependencies without requiring a concrete type.
func nilValue(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}
