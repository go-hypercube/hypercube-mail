package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"slices"
	"strings"
	"time"
)

// boundedBuffer stops MIME construction before it exceeds the configured limit.
type boundedBuffer struct {
	// buffer owns encoded bytes without bypassing the bounded Write method.
	buffer bytes.Buffer
	// ctx controls encoding; limit caps the complete representation.
	ctx   context.Context
	limit int64
}

// Write refuses cancellation and oversized writes without partially accepting them.
func (b *boundedBuffer) Write(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > b.limit-int64(b.buffer.Len()) {
		return 0, ErrMessageTooLarge
	}
	return b.buffer.Write(p)
}

// encodeMessage validates and completely constructs MIME before SMTP can connect.
func encodeMessage(ctx context.Context, m Message, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	out := &boundedBuffer{ctx: ctx, limit: limit}
	date := m.Date
	if date.IsZero() {
		date = time.Now()
	}
	id := m.MessageID
	if id == "" {
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return nil, fmt.Errorf("mail identifier: %w", err)
		}
		canonical, _ := canonicalAddress(m.From)
		domain := canonical.Address[strings.LastIndexByte(canonical.Address, '@')+1:]
		id = "<" + hex.EncodeToString(token[:]) + "@" + domain + ">"
	}
	headers := textproto.MIMEHeader{"From": {addressHeader(m.From)}, "Subject": {mime.QEncoding.Encode("UTF-8", m.Subject)}, "Date": {date.Format(time.RFC1123Z)}, "Message-Id": {id}, "Mime-Version": {"1.0"}}
	for name, group := range map[string][]Address{"To": m.To, "Cc": m.Cc, "Reply-To": m.ReplyTo} {
		if len(group) > 0 {
			values := make([]string, len(group))
			for i, a := range group {
				values[i] = addressHeader(a)
			}
			headers[name] = []string{strings.Join(values, ", ")}
		}
	}
	for name, values := range m.Headers {
		key := textproto.CanonicalMIMEHeaderKey(name)
		headers[key] = append(headers[key], values...)
	}
	if len(m.Attachments) > 0 {
		mixed := multipart.NewWriter(out)
		headers.Set("Content-Type", mime.FormatMediaType("multipart/mixed", map[string]string{"boundary": mixed.Boundary()}))
		if err := writeHeaders(out, headers); err != nil {
			return nil, err
		}
		if err := writeMixed(mixed, m); err != nil {
			return nil, err
		}
		if err := mixed.Close(); err != nil {
			return nil, err
		}
	} else if m.Text != "" && m.HTML != "" {
		alternative := multipart.NewWriter(out)
		headers.Set("Content-Type", mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": alternative.Boundary()}))
		if err := writeHeaders(out, headers); err != nil {
			return nil, err
		}
		if err := writeAlternatives(alternative, m); err != nil {
			return nil, err
		}
		if err := alternative.Close(); err != nil {
			return nil, err
		}
	} else {
		kind, body := "text/plain", m.Text
		if m.HTML != "" {
			kind, body = "text/html", m.HTML
		}
		headers.Set("Content-Type", kind+"; charset=UTF-8")
		headers.Set("Content-Transfer-Encoding", "quoted-printable")
		if err := writeHeaders(out, headers); err != nil {
			return nil, err
		}
		if err := writeQuoted(out, body); err != nil {
			return nil, err
		}
	}
	return out.buffer.Bytes(), nil
}

// writeHeaders serializes stable, folded headers and their terminating blank line.
func writeHeaders(w io.Writer, headers textproto.MIMEHeader) error {
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		for _, value := range headers[key] {
			line := key + ": " + value
			for len(line) > 78 {
				cut := strings.LastIndexAny(line[:79], " \t")
				if cut <= 0 {
					if len(line) > 998 {
						return fmt.Errorf("%w: unfoldable header", ErrInvalidMessage)
					}
					break
				}
				if _, err := io.WriteString(w, line[:cut]+"\r\n"); err != nil {
					return err
				}
				line = line[cut:]
			}
			if len(line) > 998 {
				return fmt.Errorf("%w: header line length", ErrInvalidMessage)
			}
			if _, err := io.WriteString(w, line+"\r\n"); err != nil {
				return err
			}
		}
	}
	_, err := io.WriteString(w, "\r\n")
	return err
}

// writeQuoted serializes UTF-8 text as seven-bit quoted-printable.
func writeQuoted(w io.Writer, body string) error {
	q := quotedprintable.NewWriter(w)
	if _, err := io.WriteString(q, body); err != nil {
		return err
	}
	return q.Close()
}

// writeAlternatives serializes text first and HTML second.
func writeAlternatives(w *multipart.Writer, m Message) error {
	for _, part := range []struct{ kind, body string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		p, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {part.kind + "; charset=UTF-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return err
		}
		if err := writeQuoted(p, part.body); err != nil {
			return err
		}
	}
	return nil
}

// writeMixed puts the body subtree first, followed by regular attachments.
func writeMixed(w *multipart.Writer, m Message) error {
	if m.Text != "" && m.HTML != "" {
		// The child writer's boundary is selected before its parent headers.
		child := multipart.NewWriter(io.Discard)
		p, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": child.Boundary()})}})
		if err != nil {
			return err
		}
		alternative := multipart.NewWriter(p)
		if err := alternative.SetBoundary(child.Boundary()); err != nil {
			return err
		}
		if err := writeAlternatives(alternative, m); err != nil {
			return err
		}
		if err := alternative.Close(); err != nil {
			return err
		}
	} else {
		kind, body := "text/plain", m.Text
		if m.HTML != "" {
			kind, body = "text/html", m.HTML
		}
		p, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {kind + "; charset=UTF-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return err
		}
		if err := writeQuoted(p, body); err != nil {
			return err
		}
	}
	for _, a := range m.Attachments {
		kind := a.ContentType
		if kind == "" {
			kind = "application/octet-stream"
		}
		// FormatMediaType applies RFC 2231 encoding to non-ASCII filenames.
		disposition := mime.FormatMediaType("attachment", map[string]string{"filename": a.Filename})
		if len(disposition) > 900 {
			return fmt.Errorf("%w: attachment filename length", ErrInvalidMessage)
		}
		p, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {kind}, "Content-Disposition": {disposition}, "Content-Transfer-Encoding": {"base64"}})
		if err != nil {
			return err
		}
		// 57 payload bytes encode to a complete 76-character base64 line.
		for offset := 0; offset < len(a.Data); offset += 57 {
			end := min(offset+57, len(a.Data))
			line := base64.StdEncoding.EncodeToString(a.Data[offset:end])
			if _, err := io.WriteString(p, line+"\r\n"); err != nil {
				return err
			}
		}
	}
	return nil
}
