package mail_test

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-hypercube/go-hypercube/app"
	"github.com/go-hypercube/go-hypercube/config"
	"github.com/go-hypercube/go-hypercube/database"
	"github.com/go-hypercube/go-hypercube/i18n"
	"github.com/go-hypercube/go-hypercube/plugin"
	memorycache "github.com/go-hypercube/hypercube-cache-memory"
	mail "github.com/go-hypercube/hypercube-mail"
	"github.com/go-hypercube/hypercube-mail/mailtest"
	memoryqueue "github.com/go-hypercube/hypercube-queue-memory"
	_ "github.com/mattn/go-sqlite3"
	"golang.org/x/text/language"
)

// ownedTransport detects accidental ownership transfers during application shutdown.
type ownedTransport struct {
	*mailtest.Recorder
	closed bool
}

// Close marks the externally owned test transport closed.
func (o *ownedTransport) Close() error { o.closed = true; return nil }

// TestPluginBindingsTranslatorAndOwnership uses a real host lifecycle without migrations.
func TestPluginBindingsTranslatorAndOwnership(t *testing.T) {
	cfg, err := config.NewEnvConfigFromString("")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	translator, err := i18n.New(i18n.Options{DefaultLocale: language.Arabic})
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(&app.Options{Config: cfg, Database: db, DatabaseDialect: database.SQLite, Cache: memorycache.New(), Queue: memoryqueue.New(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Translator: translator})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := a.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	renderer, err := mail.NewTemplateRenderer(mail.TemplateOptions{Overrides: fstest.MapFS{"locale.txt": {Data: []byte("{{locale}} {{dir}}")}}})
	if err != nil {
		t.Fatal(err)
	}
	transport := &ownedTransport{Recorder: mailtest.NewRecorder()}
	p, err := mail.New(mail.Options{Transport: transport, From: mail.Address{Address: "sender@example.com"}, Renderer: renderer})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "mail" || p.Version() != "v0.1.0" || len(p.Dependencies()) != 0 {
		t.Fatal("unexpected plugin identity")
	}
	if err := a.UsePlugin(p); err != nil {
		t.Fatal(err)
	}
	if err := a.Setup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := app.Resolve[*mail.Service](a)
	if app.Resolve[mail.Transport](a) != s || app.Resolve[mail.Renderer](a) != s {
		t.Fatal("service bindings differ")
	}
	content, err := s.Render(t.Context(), mail.Template{Text: "locale.txt"})
	if err != nil || content.Text != "ar rtl" {
		t.Fatal(content, err)
	}
	if err := s.Send(t.Context(), mail.Message{To: []mail.Address{{Address: "to@example.com"}}, Text: content.Text}); err != nil {
		t.Fatal(err)
	}
	if len(transport.Messages()) != 1 {
		t.Fatal("mail not submitted")
	}
	if err := a.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if transport.closed {
		t.Fatal("injected transport was closed")
	}
	if _, err := mail.New(mail.Options{}); err == nil {
		t.Fatal("invalid plugin accepted")
	}
	if err := p.Boot(t.Context(), plugin.NewAppForPlugin(&plugin.Options{})); err != nil {
		t.Fatal(err)
	}
}
