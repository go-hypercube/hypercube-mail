package mail

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	htmltemplate "html/template"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	texttemplate "text/template"

	"github.com/go-hypercube/go-hypercube/i18n"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/text"
)

// layouts contains neutral mail-owned layout defaults, with no domain catalogs.
//
//go:embed layouts/*.html
var layouts embed.FS

// Content is fully rendered UTF-8 subject and body content.
type Content struct {
	// Subject, Text, and HTML can be copied into Message before sending.
	Subject, Text, HTML string
}

// Template selects named files, data, and optional explicit locale and HTML layout.
type Template struct {
	// Subject and Text select text templates; HTML and Markdown are mutually exclusive.
	Subject, Text, HTML, Markdown string
	// Layout optionally wraps rendered HTML; empty leaves it unwrapped.
	Layout string
	// Locale overrides the context locale through the existing locale matcher.
	Locale string
	// Data is supplied unchanged to content templates. Keep it immutable during Render.
	Data any
}

// Renderer prepares content synchronously and must be safe for concurrent calls.
type Renderer interface {
	// Render returns all content atomically, honoring context and requested Locale.
	Render(context.Context, Template) (Content, error)
}

// TemplateOptions layers mail template roots by relative path.
type TemplateOptions struct {
	// Defaults applies after bundled files, in supplied order.
	Defaults []fs.FS
	// Overrides applies last. Use fs.Sub to select the application's mail directory.
	Overrides fs.FS
}

// LayoutData is the root value presented to an explicitly selected HTML layout.
type LayoutData struct {
	// Data contains the original template data.
	Data any
	// Subject and Text contain rendered, untrusted strings escaped by html/template.
	Subject, Text string
	// Body contains only HTML already prepared by the renderer.
	Body htmltemplate.HTML
	// Locale and Direction identify the matched catalog language and writing direction.
	Locale, Direction string
}

// TemplateRenderer owns immutable parsed snapshots. Base templates are never executed.
type TemplateRenderer struct {
	// text and html are cloned for every render before binding locale helpers.
	text *texttemplate.Template
	html *htmltemplate.Template
	// files identifies concrete paths and their parsed engine.
	files map[string]string
}

// NewTemplateRenderer snapshots effective .txt, .md, and .html files and validates
// syntax. Templates are trusted application code; no HTTP-only helpers are installed.
func NewTemplateRenderer(o TemplateOptions) (*TemplateRenderer, error) {
	files := map[string][]byte{}
	layers := append([]fs.FS{layouts}, o.Defaults...)
	if o.Overrides != nil {
		layers = append(layers, o.Overrides)
	}
	for _, layer := range layers {
		if nilValue(layer) {
			return nil, fmt.Errorf("%w: nil template filesystem", ErrInvalidOptions)
		}
		if err := fs.WalkDir(layer, ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			switch path.Ext(name) {
			case ".txt", ".md", ".html":
			default:
				return nil
			}
			data, err := fs.ReadFile(layer, name)
			if err != nil {
				return err
			}
			files[name] = bytes.Clone(data)
			return nil
		}); err != nil {
			return nil, fmt.Errorf("%w: template filesystem: %w", ErrInvalidOptions, err)
		}
	}
	placeholder := templateFuncs(context.Background(), "en", "ltr")
	r := &TemplateRenderer{text: texttemplate.New("mail").Option("missingkey=error").Funcs(placeholder), html: htmltemplate.New("mail").Option("missingkey=error").Funcs(htmltemplate.FuncMap(placeholder)), files: map[string]string{}}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		var err error
		if path.Ext(name) == ".html" {
			_, err = r.html.New(name).Parse(string(files[name]))
			r.files[name] = "html"
		} else {
			_, err = r.text.New(name).Parse(string(files[name]))
			r.files[name] = "text"
		}
		if err != nil {
			return nil, fmt.Errorf("%w: parse template %q: %w", ErrInvalidOptions, name, err)
		}
	}
	return r, nil
}

// Render executes a private clone with locale-bound helpers, returning no partial
// content on error. Markdown interpolations of untrusted strings should use md.
func (r *TemplateRenderer) Render(ctx context.Context, request Template) (Content, error) {
	if err := ctx.Err(); err != nil {
		return Content{}, err
	}
	if request.HTML != "" && request.Markdown != "" || request.Text == "" && request.HTML == "" && request.Markdown == "" || request.Layout != "" && request.HTML == "" && request.Markdown == "" {
		return Content{}, ErrInvalidTemplate
	}
	for name, engine := range map[string]string{request.Subject: "text", request.Text: "text", request.HTML: "html", request.Markdown: "text", request.Layout: "html"} {
		if name == "" {
			continue
		}
		if !fs.ValidPath(name) {
			return Content{}, ErrInvalidTemplate
		}
		kind, ok := r.files[name]
		if !ok {
			return Content{}, fmt.Errorf("%w: %s", ErrTemplateNotFound, name)
		}
		if kind != engine {
			return Content{}, ErrInvalidTemplate
		}
	}
	translator, err := i18n.FromContext(ctx)
	if err != nil {
		return Content{}, err
	}
	preferred := request.Locale
	if preferred == "" {
		preferred = i18n.Locale(ctx).String()
	}
	locale := translator.Match(preferred, "")
	ctx = i18n.WithLocale(i18n.WithTranslator(ctx, translator), locale)
	funcs := templateFuncs(ctx, locale.String(), i18n.Direction(locale))
	t, err := r.text.Clone()
	if err != nil {
		return Content{}, err
	}
	t = t.Option("missingkey=error").Funcs(funcs)
	h, err := r.html.Clone()
	if err != nil {
		return Content{}, err
	}
	h = h.Option("missingkey=error").Funcs(htmltemplate.FuncMap(funcs))
	result := Content{}
	for _, target := range []struct {
		name  string
		value *string
	}{{request.Subject, &result.Subject}, {request.Text, &result.Text}} {
		if target.name != "" {
			value, err := executeTemplate(ctx, t, target.name, request.Data)
			if err != nil {
				return Content{}, err
			}
			*target.value = value
		}
	}
	if request.HTML != "" {
		value, err := executeTemplate(ctx, h, request.HTML, request.Data)
		if err != nil {
			return Content{}, err
		}
		result.HTML = value
	}
	if request.Markdown != "" {
		source, err := executeTemplate(ctx, t, request.Markdown, request.Data)
		if err != nil {
			return Content{}, err
		}
		markdown := goldmark.New()
		data := []byte(source)
		document := markdown.Parser().Parse(text.NewReader(data))
		var rendered bytes.Buffer
		if err := markdown.Renderer().Render(contextWriter{ctx: ctx, w: &rendered}, data, document); err != nil {
			return Content{}, err
		}
		result.HTML = rendered.String()
		if request.Text == "" {
			plain, err := markdownText(ctx, data, document)
			if err != nil {
				return Content{}, err
			}
			result.Text = plain
		}
	}
	if request.Layout != "" {
		data := LayoutData{Data: request.Data, Subject: result.Subject, Text: result.Text, Body: htmltemplate.HTML(result.HTML), Locale: locale.String(), Direction: i18n.Direction(locale)}
		value, err := executeTemplate(ctx, h, request.Layout, data)
		if err != nil {
			return Content{}, err
		}
		result.HTML = value
	}
	if err := ctx.Err(); err != nil {
		return Content{}, err
	}
	return result, nil
}

// templateFuncs binds request-specific localization without modifying base templates.
func templateFuncs(ctx context.Context, locale, direction string) texttemplate.FuncMap {
	return texttemplate.FuncMap{"t": func(m i18n.Message) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return i18n.Translate(ctx, m)
	}, "locale": func() string { return locale }, "dir": func() string { return direction }, "md": escapeMarkdown}
}

// escapeMarkdown quotes punctuation so interpolated strings remain literal text.
func escapeMarkdown(value string) string {
	var out strings.Builder
	for _, r := range value {
		if r >= 33 && r <= 126 && strings.ContainsRune("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", r) {
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	return out.String()
}

// contextWriter checks cancellation at each template/renderer write.
type contextWriter struct {
	// ctx controls the synchronous operation; w receives complete buffered output.
	ctx context.Context
	w   io.Writer
}

// Write checks cancellation before forwarding output.
func (w contextWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.w.Write(p)
}

// templateExecutor is implemented by both standard-library template engines.
type templateExecutor interface {
	ExecuteTemplate(io.Writer, string, any) error
}

// executeTemplate buffers output so execution errors cannot expose partial content.
func executeTemplate(ctx context.Context, t templateExecutor, name string, data any) (string, error) {
	var out bytes.Buffer
	if err := t.ExecuteTemplate(contextWriter{ctx: ctx, w: &out}, name, data); err != nil {
		return "", fmt.Errorf("mail render %q: %w", name, err)
	}
	return out.String(), nil
}
