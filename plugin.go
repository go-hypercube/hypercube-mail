package mail

import (
	"context"
	"fmt"

	"github.com/go-hypercube/go-hypercube/plugin"
)

// Plugin registers mail services without acquiring connections or background work.
// A plugin instance belongs to one application lifecycle. Injected resources are borrowed.
type Plugin struct {
	// options retains validated, immutable configuration.
	options Options
	// service is initialized during registration.
	service *Service
}

// Compile-time assertions preserve the plugin, transport, and rendering contracts.
var (
	_ plugin.Plugin = (*Plugin)(nil)
	_ Transport     = (*Service)(nil)
	_ Transport     = (*SMTP)(nil)
	_ Renderer      = (*Service)(nil)
)

// New validates options without connecting and constructs an optional mail plugin.
func New(o Options) (*Plugin, error) {
	s, err := NewService(o)
	if err != nil {
		return nil, err
	}
	return &Plugin{options: s.options}, nil
}

// Name returns the plugin namespace.
func (*Plugin) Name() string { return "mail" }

// Version returns the plugin API version.
func (*Plugin) Version() string { return "v0.1.0" }

// Dependencies is empty because mail uses host services and injected transports.
func (*Plugin) Dependencies() []plugin.DependencyDesc { return nil }

// Register inherits the application translator and binds synchronous mail services.
func (p *Plugin) Register(ctx context.Context, a *plugin.App) (*plugin.Registration, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a == nil {
		return nil, fmt.Errorf("%w: plugin application required", ErrInvalidOptions)
	}
	o := p.options
	if o.Instrumentation == nil {
		o.Instrumentation = a.Instrumentation()
	}
	o.Translator = a.Translator()
	o.Events = a.Events
	s, err := NewService(o)
	if err != nil {
		return nil, err
	}
	p.service = s
	plugin.Bind[*Service](*a, s)
	plugin.Bind[Transport](*a, s)
	plugin.Bind[Renderer](*a, s)
	return &plugin.Registration{}, nil
}

// Boot checks registration and cancellation; it starts no workers or connections.
func (p *Plugin) Boot(ctx context.Context, _ *plugin.App) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.service == nil {
		return fmt.Errorf("%w: register before boot", ErrInvalidOptions)
	}
	return nil
}
