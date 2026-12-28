package mail

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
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
