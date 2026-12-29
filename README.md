# Hypercube Mail

Independent, synchronous mail delivery and rendering for Go applications and
Hypercube plugins. SMTP, MIME encoding, Markdown, layouts, localization, regular
byte-backed attachments, and an in-memory testing recorder are included.

The module does not start delivery workers, queue messages, retry submissions,
persist inboxes, or implement notifications. Auth composes this service through the notification mail adapter; notification
owns encrypted queueing, expiry, delivery observations, and retries.

## Standalone delivery

```go
import (
    "context"

    mail "github.com/go-hypercube/hypercube-mail"
)

func send(ctx context.Context) error {
    transport, err := mail.NewSMTP(mail.SMTPOptions{
        Address: "smtp.example.com:587",
        Username: "account",
        Password: "configured-secret",
    })
    if err != nil {
        return err
    }
    service, err := mail.NewService(mail.Options{
        Transport: transport,
        From: mail.Address{Name: "Reports", Address: "reports@example.com"},
    })
    if err != nil {
        return err
    }
    return service.Send(ctx, mail.Message{
        To: []mail.Address{{Name: "Alice", Address: "alice@example.com"}},
        Subject: "Your report",
        Text: "Your report is attached.",
        HTML: "<p>Your report is attached.</p>",
        Attachments: []mail.Attachment{{
            Filename: "report.csv",
            ContentType: "text/csv",
            Data: []byte("total\n42\n"),
        }},
    })
}
```

No application, database, cache, or queue is needed. Implement
`Transport.Send(context.Context, mail.Message) error` to use another provider,
or use `TransportFunc`. Transports must honor cancellation, support concurrent
calls, and avoid mutating or retaining messages after returning.

`Message.From` overrides the default sender. `Cc`, `Bcc`, and `ReplyTo` are
address slices. SMTP submits the union of To/Cc/Bcc, deduplicating identical
mailboxes, and never writes a Bcc header. Any recipient rejection aborts before
DATA, without partial delivery. At least one recipient and a body or attachment
are required. A zero-length attachment is valid.

Mailbox addresses must use ASCII, including punycode domains when needed.
Display names, subjects, text, HTML, and filenames support UTF-8. `Headers` permits
ASCII extension headers such as `X-Report-ID` or `List-Unsubscribe`; addressing,
trace, MIME, Date, Message-ID, and Bcc headers are reserved. Raw header controls
are rejected before encoding. `Date` and `MessageID` are generated when omitted.

SMTP requires verified STARTTLS. Set `ImplicitTLS: true` for immediate TLS, often
on port 465. TLS 1.2 or later, hostname verification, and trusted certificates are
mandatory; there is no plaintext or skip-verification mode. Supply `TLSConfig`
with private `RootCAs` or an explicit `ServerName` when necessary. The constructor
clones the TLS configuration and root pool; keep any supplied callbacks, private
keys, and client certificate data immutable. It never contacts the server.

`Service` and `SMTP` each default to a ten-second timeout and honor an earlier
caller deadline. Typed zero values select defaults; negative durations are
invalid. `SMTPOptions.MaxMessageBytes` defaults to 25 MiB of complete encoded
MIME, including base64 expansion. Oversized or invalid messages fail before
dialing. A custom transport defines its own provider limits.

Each SMTP send opens and closes one connection. Positive acknowledgment after
DATA is success even if QUIT subsequently fails. An error before acknowledgment
can leave acceptance uncertain; this module never automatically retries.

## Configuration

Start from `mail.DefaultOptions()`, set `From` to a valid mailbox and `Transport`
to an explicitly constructed sender, then call `mail.NewService` or `mail.New`.
`Options.Timeout` defaults to 10s and must be positive. `SMTPOptions.Address`
requires a numeric host:port. Username and password are optional; implicit TLS
is false (STARTTLS is required), and `MaxMessageBytes` defaults to 26214400.
Negative limits and timeouts fail construction. TLS roots, templates, translator,
and transports are typed dependencies and remain caller-owned. Construction does no I/O.
The standalone example maps its own MAIL_* environment conventions into these options.

## Templates, Markdown, and layouts

```go
renderer, err := mail.NewTemplateRenderer(mail.TemplateOptions{
    Defaults: []fs.FS{libraryTemplates},
    Overrides: applicationMailTemplates,
})
if err != nil {
    return err
}
service, err := mail.NewService(mail.Options{
    Transport: transport,
    From: mail.Address{Address: "reports@example.com"},
    Renderer: renderer,
    Translator: translator,
})
if err != nil {
    return err
}
content, err := service.Render(ctx, mail.Template{
    Subject: "reports/subject.txt",
    Markdown: "reports/body.md",
    Layout: "layouts/default.html",
    Locale: "ar",
    Data: data,
})
if err != nil {
    return err
}
return service.Send(ctx, mail.Message{
    To: recipients,
    Subject: content.Subject,
    Text: content.Text,
    HTML: content.HTML,
})
```

Template roots contain relative `.txt`, `.md`, and `.html` paths. For an existing
application template filesystem, use `fs.Sub(applicationTemplates, "mail")` as
`Overrides`. Overlay precedence is bundled layouts, each `Defaults` filesystem in
order, then application overrides. Matching paths replace complete files.
Construction snapshots files and parses them in lexical order; reconstruct the
renderer to reload files. Go `{{template "partial.html" .}}` includes reusable
partials in the corresponding engine.

Subject, Text, and Markdown use `text/template`; HTML and layouts use
`html/template`. Missing map keys fail. Subject templates must produce a single
line; use whitespace trimming such as `{{t .Title -}}` to discard a source file's
trailing newline. Errors return no partial content.

Choose HTML or Markdown, not both. Markdown uses CommonMark and produces HTML
plus readable plain text preserving paragraphs, lists, code, and link destinations.
An explicit Text template replaces the generated text alternative. Raw HTML and
unsafe URLs are disabled in Markdown. Use `{{md .Name}}` or `{{md (t .Greeting)}}`
when inserting untrusted strings, so Markdown punctuation remains literal.
Templates are trusted application code. Direct `Message.HTML` is already authored
HTML and is not sanitized by the service.

`Layout` explicitly wraps HTML; empty leaves it unwrapped. The bundled neutral
`layouts/default.html` sets language and writing direction. Layouts receive
`LayoutData`: `Data` is original input, `Subject` and `Text` are escaped strings,
`Body` is trusted renderer-produced HTML, and `Locale`/`Direction` identify the
matched language. Text layouts and Markdown components can use template includes.

## Localization

Mail reuses core `i18n.Translator`, `i18n.Message`, and context locale handling.
It owns no domain translation catalogs. Applications supply catalogs through the
existing translator; application overrides retain existing precedence and fallback.

Helpers are `t(i18n.Message) (string, error)`, `locale() string`, `dir() string`,
and `md(string) string`. Pass descriptors through template data, for example:

```go
data := map[string]any{
    "Greeting": i18n.Message{
        ID: "reports.greeting",
        Data: map[string]any{"Name": "Alice"},
    },
}
```

A configured service translator overrides the context translator. Otherwise use
the context translator or core defaults. A nonempty `Template.Locale` overrides
the context locale; unsupported values fall back through the existing matcher.
The renderer also works directly with `i18n.WithTranslator`/`i18n.WithLocale`.
Locale helper bindings are private to each render, including concurrent renders.
Custom renderers must honor the same context, locale, and atomic-output contract.

## Plugin integration and ownership

Create `mail.New(options)` and call `application.UsePlugin` before Setup. The
`mail` plugin is version `v0.1.0`, declares no plugin dependencies, and inherits
the application's translator. Resolve `*mail.Service`, `mail.Transport`, or
`mail.Renderer`; the interface bindings both reference the service. Registration
and Boot perform no network operations and start no workers.

Message slices, headers, and attachment bytes remain caller-owned and must stay
unchanged until Send returns. Attachments must be loaded into memory first;
streaming, inline content IDs, and storage integration are outside this release.
The service never closes injected transports or renderers, even when they expose
`Close`. Stop and join all callers before closing such shared resources. SMTP
has no persistent resources requiring Close.

Rendering executes synchronously with cancellation checks during output.
Application-provided template data methods, functions, renderers, and dialers must
cooperate with cancellation; the module cannot forcibly stop arbitrary Go code.

## Tests and runnable examples

`mailtest.NewRecorder()` implements Transport and stores deep copies of successful
messages. `Messages()` returns independent copies, and `Reset()` releases retained
content. Its zero value is usable and concurrent access is supported. It deliberately
retains message content for tests; production transports must not.

```sh
go run ./examples/standalone
go run ./examples/standalone -locale ar
# Requires the shared MAIL_* configuration above and an explicit MAIL_TO:
go run ./examples/standalone -send
```

Default example execution uses the recorder and sends no network traffic. The
plugin example demonstrates registering mail with an existing host. Executable
examples and protocol tests use local data; no public SMTP server is required.

Keep this checkout beside core for development. Its only local module replacement
is `../go-hypercube`. CI checks out that sibling layout. Before publishing an
installable release, pin a published core version and remove the local replacement.

```sh
go mod tidy
make fmt
make lint
make test
go test -race -count=1 -timeout=5m ./...
```

SMTP tests use buffered in-memory pipes, private test certificates, explicit phase
barriers, and virtual-time deadline tests. They require no listening sockets,
SMTP daemon, external credentials, or sleeps for synchronization.

Shared application cache and queue are optional. Injected resources remain caller-owned. Synchronous operations need no shared application cache or queue.

Local CI compatibility: run `make ci-check` before pushing changes. See
[local CI checks](docs/local-ci.md) for prerequisites, full tests, and logs.

## Developer workbench

Call `RegisterInspector(inspector)` before application setup to register this
module's typed event adapter. Construct the inspector before the app and call
`inspector.Attach(app)` before `Setup`. The workbench requires an application
redactor and explicit route authorization; see the core `inspect` package.

Plugins inherit their application event client. Standalone services can supply
`Options.Events`. Send start/outcome observations retain metadata and correlation,
while preserving submission results and transport ownership. Content is disabled
by default: both `Options.CaptureContent` and inspector `Previews.Content` must be
explicitly enabled. Each content preview is bounded to 8 KiB; oversized content is
omitted and marked truncated. Application redaction still applies before storage.
