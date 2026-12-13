package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

// decodedPart retains semantic content from independently parsed MIME.
type decodedPart struct{ kind, filename, body string }

// readParts independently decodes a MIME tree, preserving leaf order.
func readParts(t *testing.T, header map[string][]string, body io.Reader) []decodedPart {
	t.Helper()
	kind, params, err := mime.ParseMediaType(header["Content-Type"][0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(kind, "multipart/") {
		var result []decodedPart
		r := multipart.NewReader(body, params["boundary"])
		for {
			p, err := r.NextRawPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			result = append(result, readParts(t, p.Header, p)...)
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	if values := header["Content-Transfer-Encoding"]; len(values) > 0 {
		switch values[0] {
		case "quoted-printable":
			body = quotedprintable.NewReader(body)
		case "base64":
			body = base64.NewDecoder(base64.StdEncoding, body)
		}
	}
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	filename := ""
	if values := header["Content-Disposition"]; len(values) > 0 {
		_, p, err := mime.ParseMediaType(values[0])
		if err != nil {
			t.Fatal(err)
		}
		filename = p["filename"]
	}
	return []decodedPart{{kind, filename, string(data)}}
}

// TestMIMEAlternativesAttachmentsAndUTF8 verifies the full independent wire representation.
func TestMIMEAlternativesAttachmentsAndUTF8(t *testing.T) {
	m := validMessage()
	m.Subject = strings.Repeat("مرحبا ", 30)
	m.HTML = "<p>مرحبا 世界</p>"
	m.Cc = []Address{{Name: "صديق", Address: "cc@example.com"}}
	m.Bcc = []Address{{Address: "hidden@example.com"}}
	m.ReplyTo = []Address{{Address: "reply@example.com"}}
	m.Date = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	m.MessageID = "<fixed@example.com>"
	m.Headers = map[string][]string{"X-Tag": {"one", "two"}}
	m.Attachments = []Attachment{{Filename: "تقرير.pdf", ContentType: "application/pdf", Data: []byte{0, 1, 255, '\r', '\n'}}, {Filename: "empty.txt"}}
	wire, err := encodeMessage(t.Context(), m, 25<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range wire {
		if b >= 128 {
			t.Fatal("wire must be seven-bit safe")
		}
	}
	for _, line := range bytes.Split(wire, []byte("\r\n")) {
		if len(line) > 998 {
			t.Fatal("overlong MIME line")
		}
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Header.Get("Bcc") != "" || parsed.Header.Get("Reply-To") == "" || parsed.Header.Get("Cc") == "" {
		t.Fatal("address header mismatch")
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject"))
	if err != nil || subject != m.Subject {
		t.Fatalf("subject %q: %v", subject, err)
	}
	from, err := parsed.Header.AddressList("From")
	if err != nil || from[0].Name != m.From.Name {
		t.Fatalf("from %v: %v", from, err)
	}
	if parsed.Header.Get("Message-Id") != m.MessageID {
		t.Fatal("message identifier lost")
	}
	parts := readParts(t, parsed.Header, parsed.Body)
	if len(parts) != 4 || parts[0].kind != "text/plain" || parts[1].kind != "text/html" || parts[2].filename != m.Attachments[0].Filename || parts[2].body != string(m.Attachments[0].Data) || parts[3].body != "" {
		t.Fatalf("parts: %+v", parts)
	}
	if parts[0].body != m.Text || parts[1].body != m.HTML {
		t.Fatal("content changed")
	}
}

// TestMIMESinglePartsAndLimits checks minimal representations and preflight limits.
func TestMIMESinglePartsAndLimits(t *testing.T) {
	for _, html := range []bool{false, true} {
		m := validMessage()
		if html {
			m.HTML = "<p>Hello</p>"
			m.Text = ""
		}
		wire, err := encodeMessage(t.Context(), m, 25<<20)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		parts := readParts(t, parsed.Header, parsed.Body)
		if len(parts) != 1 {
			t.Fatal(parts)
		}
		if parsed.Header.Get("Date") == "" || parsed.Header.Get("Message-Id") == "" {
			t.Fatal("missing generated metadata")
		}
		if _, err := encodeMessage(t.Context(), m, int64(len(wire)-100)); !errors.Is(err, ErrMessageTooLarge) {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := encodeMessage(ctx, validMessage(), 25<<20); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	m := validMessage()
	m.Subject = strings.Repeat("x", 1100)
	if _, err := encodeMessage(t.Context(), m, 25<<20); !errors.Is(err, ErrInvalidMessage) {
		t.Fatal("unfoldable header accepted", err)
	}
}
