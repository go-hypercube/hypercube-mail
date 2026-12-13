// Command standalone renders a localized report and records it by default.
// Set MAIL_* configuration and pass -send for synchronous verified SMTP delivery.
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	netmail "net/mail"
	"os"
	"os/signal"
	"syscall"

	"github.com/go-hypercube/go-hypercube/config"
	"github.com/go-hypercube/go-hypercube/i18n"
	mail "github.com/go-hypercube/hypercube-mail"
	"github.com/go-hypercube/hypercube-mail/mailtest"
)

// resources contains example-owned content and translation catalogs.
//
//go:embed templates/* locales/*
var resources embed.FS

// main owns process cancellation and reports errors without logging content.
func main() {
	send := flag.Bool("send", false, "submit through configured SMTP instead of recording")
	locale := flag.String("locale", "en", "requested catalog locale")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *send, *locale); err != nil {
		slog.Error("mail example failed", "error", err)
		os.Exit(1)
	}
}

// run demonstrates independent rendering and sending without application services.
func run(ctx context.Context, send bool, locale string) error {
	options := mail.Options{Transport: mailtest.NewRecorder(), From: mail.Address{Address: "reports@example.com"}}
	to := mail.Address{Address: "reader@example.com"}
	if send {
		cfg, err := config.NewEnvConfig("")
		if err != nil {
			return err
		}
		options, err = mail.OptionsFromConfig(cfg)
		if err != nil {
			return err
		}
		if err := config.Require(cfg, "MAIL_TO"); err != nil {
			return err
		}
		parsed, err := netmail.ParseAddress(cfg.ReadString("MAIL_TO"))
		if err != nil {
			return fmt.Errorf("MAIL_TO: %w", err)
		}
		to = *parsed
	}
	files, err := fs.Sub(resources, "templates")
	if err != nil {
		return err
	}
	options.Renderer, err = mail.NewTemplateRenderer(mail.TemplateOptions{Overrides: files})
	if err != nil {
		return err
	}
	catalogs, err := fs.Sub(resources, "locales")
	if err != nil {
		return err
	}
	options.Translator, err = i18n.New(i18n.Options{Catalogs: catalogs})
	if err != nil {
		return err
	}
	service, err := mail.NewService(options)
	if err != nil {
		return err
	}
	data := map[string]any{"Title": i18n.Message{ID: "example.report.title"}, "Greeting": i18n.Message{ID: "example.report.greeting", Data: map[string]any{"Name": "Alice"}}}
	content, err := service.Render(ctx, mail.Template{Subject: "subject.txt", Markdown: "report.md", Layout: "layouts/default.html", Locale: locale, Data: data})
	if err != nil {
		return err
	}
	if err := service.Send(ctx, mail.Message{To: []mail.Address{to}, Subject: content.Subject, Text: content.Text, HTML: content.HTML, Attachments: []mail.Attachment{{Filename: "report.csv", ContentType: "text/csv", Data: []byte("total\n42\n")}}}); err != nil {
		return err
	}
	fmt.Println("Mail submitted successfully.")
	return nil
}
