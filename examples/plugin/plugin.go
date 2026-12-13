// Package pluginexample demonstrates adding mail to an existing Hypercube host.
package pluginexample

import (
	"github.com/go-hypercube/go-hypercube/app"
	mail "github.com/go-hypercube/hypercube-mail"
)

// Install registers an explicitly configured transport before application setup.
// After Setup, app.Resolve[mail.Transport](application) uses the configured service.
// The caller owns transport and closes it only after all senders have stopped.
func Install(application *app.App, transport mail.Transport) error {
	p, err := mail.New(mail.Options{Transport: transport, From: mail.Address{Address: "reports@example.com"}})
	if err != nil {
		return err
	}
	return application.UsePlugin(p)
}
