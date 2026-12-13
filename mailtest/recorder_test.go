package mailtest_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	mail "github.com/go-hypercube/hypercube-mail"
	"github.com/go-hypercube/hypercube-mail/mailtest"
)

// TestRecorderOwnsSnapshots exercises recording, snapshots, cancellation, and reset.
func TestRecorderOwnsSnapshots(t *testing.T) {
	r := mailtest.NewRecorder()
	m := mail.Message{From: mail.Address{Address: "from@example.com"}, To: []mail.Address{{Address: "to@example.com"}}, Text: "hi", Headers: map[string][]string{"X-Tag": {"one"}}, Attachments: []mail.Attachment{{Filename: "a", Data: []byte{1}}}}
	if err := r.Send(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	m.To[0].Address = "changed@example.com"
	m.Headers["X-Tag"][0] = "changed"
	m.Attachments[0].Data[0] = 2
	got := r.Messages()
	if got[0].To[0].Address != "to@example.com" || got[0].Headers.Get("X-Tag") != "one" || got[0].Attachments[0].Data[0] != 1 {
		t.Fatal("retained caller memory")
	}
	got[0].Attachments[0].Data[0] = 3
	if r.Messages()[0].Attachments[0].Data[0] != 1 {
		t.Fatal("returned internal memory")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Send(ctx, m); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	r.Reset()
	if len(r.Messages()) != 0 {
		t.Fatal("reset failed")
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if err := r.Send(t.Context(), m); err != nil {
				t.Error(err)
			}
			_ = r.Messages()
		})
	}
	wg.Wait()
	if len(r.Messages()) != 16 {
		t.Fatal("lost concurrent messages")
	}
}
