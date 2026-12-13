package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	netmail "net/mail"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"
)

// TestSMTPHelloDeadlineIdentity catches Extension swallowing failed EHLO/HELO.
func TestSMTPHelloDeadlineIdentity(t *testing.T) {
	cert, roots := smtpCertificate(t, false)
	for _, deadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "deadline"}[deadline], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				client, server := bufferedPair(t)
				entered := make(chan struct{})
				peerDone := make(chan smtpSession, 1)
				go func() {
					peerDone <- smtpPeer(server, cert, false, true, "", func(phase string) bool {
						if phase != "EHLO" {
							return false
						}
						close(entered)
						<-ctx.Done()
						return true
					})
				}()
				s, err := NewSMTP(SMTPOptions{Address: "smtp.example.com:587", TLSConfig: &tls.Config{RootCAs: roots}, Timeout: time.Second, DialContext: func(context.Context, string, string) (net.Conn, error) { return client, nil }})
				if err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- s.Send(ctx, validMessage()) }()
				<-entered
				want := error(context.Canceled)
				if deadline {
					want = context.DeadlineExceeded
					time.Sleep(time.Second)
				} else {
					cancel()
				}
				err = <-done
				cancel()
				<-peerDone
				if !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
			})
		})
	}
}

// TestMIMERejectsOverlongAttachmentHeader catches unfolded multipart part headers.
func TestMIMERejectsOverlongAttachmentHeader(t *testing.T) {
	m := validMessage()
	m.Attachments = []Attachment{{Filename: "file.txt", ContentType: "text/plain; name=" + strings.Repeat("x", 1500)}}
	if _, err := encodeMessage(t.Context(), m, 25<<20); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("overlong part header accepted: %v", err)
	}
}

// TestMarkdownLiteralEntitiesAndNestedLists catches disagreement between alternatives.
func TestMarkdownLiteralEntitiesAndNestedLists(t *testing.T) {
	for _, tc := range []struct{ name, source, data, want string }{
		{"escaped entity", "{{md .}}", "&copy;", "&copy;"},
		{"bare entity", "&copy", "", "&copy"},
		{"bare not", "&not", "", "&not"},
		{"escaped ampersand", `\&copy;`, "", "&copy;"},
		{"real entity", "&copy; &#65;", "", "© A"},
		{"link entity", "[go](https://example.com/?x=1&amp;y=2)", "", "go (https://example.com/?x=1&y=2)"},
		{"nested lists", "- parent\n  - child\n- sibling", "", "- parent\n  - child"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewTemplateRenderer(TemplateOptions{Overrides: fstest.MapFS{"body.md": {Data: []byte(tc.source)}}})
			if err != nil {
				t.Fatal(err)
			}
			got, err := r.Render(t.Context(), Template{Markdown: "body.md", Data: tc.data})
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "nested lists" {
				if !strings.Contains(got.Text, tc.want) {
					t.Fatalf("got %q", got.Text)
				}
			} else if got.Text != tc.want {
				t.Fatalf("got %q, want %q", got.Text, tc.want)
			}
		})
	}
}

// TestQuotedMailboxes preserves standard-library canonical and quoted inputs.
func TestQuotedMailboxes(t *testing.T) {
	cert, roots := smtpCertificate(t, false)
	for _, input := range []string{`"customer support"@example.com`, `"customer@support"@example.com`} {
		parsed, err := netmail.ParseAddress(input)
		if err != nil {
			t.Fatal(err)
		}
		for _, address := range []Address{*parsed, {Address: input}} {
			m := validMessage()
			m.From = address
			m.To = []Address{address}
			if err := m.Validate(); err != nil {
				t.Errorf("%q: %v", address.Address, err)
				continue
			}
			wire, err := encodeMessage(t.Context(), m, 25<<20)
			if err != nil {
				t.Fatal(err)
			}
			message, err := netmail.ReadMessage(bytes.NewReader(wire))
			if err != nil {
				t.Fatal(err)
			}
			from, err := message.Header.AddressList("From")
			if err != nil || from[0].Address != parsed.Address {
				t.Fatalf("mailbox changed: %v %v", from, err)
			}
			if !validMessageID(message.Header.Get("Message-Id")) {
				t.Fatal("invalid generated identifier")
			}
			client, server := bufferedPair(t)
			done := make(chan smtpSession, 1)
			go func() { done <- smtpPeer(server, cert, false, true, "", nil) }()
			s, err := NewSMTP(SMTPOptions{Address: "smtp.example.com:587", TLSConfig: &tls.Config{RootCAs: roots}, DialContext: func(context.Context, string, string) (net.Conn, error) { return client, nil }})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Send(t.Context(), m); err != nil {
				t.Fatal(err)
			}
			commands := strings.Join((<-done).commands, "\n")
			if !strings.Contains(commands, "MAIL FROM:<"+input+">") || !strings.Contains(commands, "RCPT TO:<"+input+">") {
				t.Fatalf("incorrect SMTP quoting: %s", commands)
			}
		}
	}
}

// TestTLSConfigurationSlicesAreSnapshots catches tls.Config.Clone's shallow slices.
func TestTLSConfigurationSlicesAreSnapshots(t *testing.T) {
	cfg := &tls.Config{NextProtos: []string{"smtp"}, CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}, CurvePreferences: []tls.CurveID{tls.X25519}, EncryptedClientHelloConfigList: []byte{1}}
	s, err := NewSMTP(SMTPOptions{Address: "smtp.example.com:587", TLSConfig: cfg})
	if err != nil {
		t.Fatal(err)
	}
	cfg.NextProtos[0] = "changed"
	cfg.CipherSuites[0] = 0
	cfg.CurvePreferences[0] = 0
	cfg.EncryptedClientHelloConfigList[0] = 0
	got := s.options.TLSConfig
	if got.NextProtos[0] != "smtp" || got.CipherSuites[0] != tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256 || got.CurvePreferences[0] != tls.X25519 || got.EncryptedClientHelloConfigList[0] != 1 {
		t.Fatal("mutable TLS fields retained")
	}
}

// TestMessageIDDotAtoms rejects malformed identifiers before transport submission.
func TestMessageIDDotAtoms(t *testing.T) {
	for _, id := range []string{"<.a@example.com>", "<a..b@example.com>", "<a@example..com>", "<a@.>", "<a.@example.com>"} {
		m := validMessage()
		m.MessageID = id
		if err := m.Validate(); !errors.Is(err, ErrInvalidMessage) {
			t.Errorf("accepted %q: %v", id, err)
		}
	}
}
