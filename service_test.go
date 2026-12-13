package mail

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-hypercube/go-hypercube/config"
)

// TestServiceDefaultsTimeoutAndFailures exercises synchronous, bounded transport delegation.
func TestServiceDefaultsTimeoutAndFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		from := Address{Address: "default@example.com"}
		m := validMessage()
		m.From = Address{}
		s, err := NewService(Options{From: from, Transport: TransportFunc(func(ctx context.Context, got Message) error {
			if got.From != from {
				t.Error("default sender lost")
			}
			<-ctx.Done()
			return ctx.Err()
		})})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if err := s.Send(t.Context(), m); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 10*time.Second {
			t.Fatal(err, time.Since(start))
		}
		if m.From != (Address{}) {
			t.Fatal("caller message mutated")
		}
	})
	var transport *SMTP
	for _, o := range []Options{{}, {Transport: transport}, {Transport: TransportFunc(nil)}, {Transport: TransportFunc(func(context.Context, Message) error { return nil }), Timeout: -1}} {
		if _, err := NewService(o); !errors.Is(err, ErrInvalidOptions) {
			t.Fatal(err)
		}
	}
	want := errors.New("provider failed")
	s, err := NewService(Options{Transport: TransportFunc(func(context.Context, Message) error { return want })})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(t.Context(), validMessage()); !errors.Is(err, want) {
		t.Fatal(err)
	}
}

// TestMailConfig requires explicit MAIL settings and rejects invalid present values.
func TestMailConfig(t *testing.T) {
	base := "MAIL_FROM=Accounts <accounts@example.com>\nMAIL_SMTP_ADDRESS=smtp.example.com:587\n"
	c, err := config.NewEnvConfigFromString(base + "MAIL_TIMEOUT=3s\nMAIL_MAX_MESSAGE_BYTES=12345\nMAIL_SMTP_IMPLICIT_TLS=true\n")
	if err != nil {
		t.Fatal(err)
	}
	o, err := OptionsFromConfig(c)
	if err != nil {
		t.Fatal(err)
	}
	smtp := o.Transport.(*SMTP)
	if o.Timeout != 3*time.Second || o.From.Name != "Accounts" || !smtp.options.ImplicitTLS || smtp.options.MaxMessageBytes != 12345 {
		t.Fatal("lost config", o)
	}
	for _, setting := range []string{"MAIL_TIMEOUT=0s", "MAIL_TIMEOUT=bad", "MAIL_MAX_MESSAGE_BYTES=0", "MAIL_MAX_MESSAGE_BYTES=bad", "MAIL_SMTP_IMPLICIT_TLS=bad", "MAIL_FROM=bad", "MAIL_SMTP_ADDRESS=bad"} {
		c, err := config.NewEnvConfigFromString(base + setting + "\n")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := OptionsFromConfig(c); err == nil || !strings.Contains(err.Error(), strings.Split(setting, "=")[0]) {
			t.Fatalf("setting %s: %v", setting, err)
		}
	}
	c, err = config.NewEnvConfigFromString("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = OptionsFromConfig(c); err == nil {
		t.Fatal("missing SMTP config accepted")
	}
}
