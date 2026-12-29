package mail

import (
	"context"
	"strconv"

	"github.com/go-hypercube/go-hypercube/inspect"
)

// RegisterInspector installs the typed mail event adapter before application Setup.
// Content requires Options.CaptureContent and inspector Previews.Content explicitly.
func RegisterInspector(i *inspect.Inspector) error {
	return inspect.Register(i, func(_ context.Context, e SendEvent) inspect.Observation {
		return inspect.Observation{ID: e.ID, Category: "mail", Title: "mail send", Status: string(e.Status), Duration: e.Duration, Error: e.Error, Truncated: e.Truncated, Data: map[string]string{"recipients": strconv.Itoa(e.Recipients), "stack": e.Stack, "subject": e.Subject, "text": e.Text, "html": e.HTML}}
	})
}
