package mail

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/go-hypercube/go-hypercube/i18n"
	"golang.org/x/text/language"
)

// TestTemplateOverlaysLocalizationAndIsolation catches shared locale closures and lost overrides.
func TestTemplateOverlaysLocalizationAndIsolation(t *testing.T) {
	translator, err := i18n.New(i18n.Options{Catalogs: fstest.MapFS{
		"en.json": {Data: []byte(`{"app.greeting":"Hello {{.Name}}"}`)},
		"ar.json": {Data: []byte(`{"app.greeting":"أهلاً {{.Name}}"}`)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defaults := fstest.MapFS{"subject.txt": {Data: []byte(`{{t .Greeting}}`)}, "body.md": {Data: []byte("# {{md .Name}}\n\n[Open](https://example.com)\n\n- first\n- second\n\n`code`\n\n<script>alert(1)</script>\n\n[unsafe](javascript:alert(1))")}, "body.html": {Data: []byte(`{{template "partial.html" .}}`)}, "partial.html": {Data: []byte(`<p>{{.Name}}</p>`)}}
	overrides := fstest.MapFS{"partial.html": {Data: []byte(`<strong>{{.Name}}</strong>`)}}
	r, err := NewTemplateRenderer(TemplateOptions{Defaults: []fs.FS{defaults}, Overrides: overrides})
	if err != nil {
		t.Fatal(err)
	}
	// Construction snapshots files, so later filesystem changes do not affect sends.
	overrides["partial.html"] = &fstest.MapFile{Data: []byte("changed")}
	data := map[string]any{"Name": "<b>Alice</b>", "Greeting": i18n.Message{ID: "app.greeting", Data: map[string]any{"Name": "Alice"}}}
	ctx := i18n.WithTranslator(t.Context(), translator)
	var wg sync.WaitGroup
	for range 10 {
		for _, locale := range []string{"ar", "en"} {
			wg.Go(func() {
				got, err := r.Render(ctx, Template{Subject: "subject.txt", HTML: "body.html", Layout: "layouts/default.html", Locale: locale, Data: data})
				if err != nil {
					t.Error(err)
					return
				}
				want := "Hello Alice"
				direction := "ltr"
				if locale == "ar" {
					want = "أهلاً Alice"
					direction = "rtl"
				}
				if got.Subject != want || !strings.Contains(got.HTML, `dir="`+direction+`"`) || !strings.Contains(got.HTML, "<strong>&lt;b&gt;Alice&lt;/b&gt;</strong>") {
					t.Errorf("unexpected content: %+v", got)
				}
			})
		}
	}
	wg.Wait()
	got, err := r.Render(ctx, Template{Markdown: "body.md", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.HTML, "<script>") || strings.Contains(got.HTML, `href="javascript:`) || !strings.Contains(got.HTML, "&lt;b&gt;Alice&lt;/b&gt;") {
		t.Fatal("unsafe Markdown HTML", got.HTML)
	}
	for _, text := range []string{"<b>Alice</b>", "Open (https://example.com)", "- first", "- second", "code"} {
		if !strings.Contains(got.Text, text) {
			t.Fatalf("missing %q in %q", text, got.Text)
		}
	}
}

// TestTemplateErrorsAndTextOverride checks atomic errors and explicit text alternatives.
func TestTemplateErrorsAndTextOverride(t *testing.T) {
	r, err := NewTemplateRenderer(TemplateOptions{Defaults: []fs.FS{fstest.MapFS{"body.md": {Data: []byte("# Heading")}, "text.txt": {Data: []byte("Explicit {{.Name}}")}, "broken.txt": {Data: []byte("prefix {{.Missing}}")}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		request Template
		want    error
	}{
		{Template{Text: "missing.txt"}, ErrTemplateNotFound},
		{Template{Text: "../body.txt"}, ErrInvalidTemplate},
		{Template{HTML: "a.html", Markdown: "body.md"}, ErrInvalidTemplate},
		{Template{Text: "text.txt", Layout: "layouts/default.html"}, ErrInvalidTemplate},
		{Template{}, ErrInvalidTemplate},
	} {
		if _, err := r.Render(t.Context(), tc.request); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
	}
	if got, err := r.Render(t.Context(), Template{Text: "broken.txt", Data: map[string]any{}}); err == nil || got != (Content{}) {
		t.Fatal("partial content on error", got, err)
	}
	got, err := r.Render(t.Context(), Template{Text: "text.txt", Markdown: "body.md", Data: map[string]any{"Name": "Alice"}})
	if err != nil || got.Text != "Explicit Alice" {
		t.Fatal(got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.Render(ctx, Template{Markdown: "body.md"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := NewTemplateRenderer(TemplateOptions{Overrides: fstest.MapFS{"bad.html": {Data: []byte("{{")}}}); !errors.Is(err, ErrInvalidOptions) {
		t.Fatal(err)
	}
	translator, err := i18n.New(i18n.Options{DefaultLocale: language.Arabic})
	if err != nil {
		t.Fatal(err)
	}
	r, err = NewTemplateRenderer(TemplateOptions{Overrides: fstest.MapFS{"locale.txt": {Data: []byte("{{locale}} {{dir}}")}, "subject.txt": {Data: []byte("{{t .}}")}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err = r.Render(i18n.WithTranslator(t.Context(), translator), Template{Text: "locale.txt", Locale: "unsupported-language"})
	if err != nil || got.Text != "ar rtl" {
		t.Fatal(got, err)
	}
	if _, err := r.Render(t.Context(), Template{Subject: "subject.txt", Text: "locale.txt", Data: i18n.Message{ID: "missing.key"}}); !errors.Is(err, i18n.ErrMessageNotFound) {
		t.Fatal(err)
	}
}
