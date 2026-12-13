package mail

import (
	"errors"
	"net/textproto"
	"strings"
	"testing"
)

// validMessage supplies independent valid input for validation and transport tests.
func validMessage() Message {
	return Message{From: Address{Name: "حسابات", Address: "sender@example.com"}, To: []Address{{Address: "to@example.com"}}, Subject: "مرحبا", Text: "Hello 世界"}
}

// TestMessageValidation checks user-controlled fields before any wire encoding.
func TestMessageValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Message)
	}{
		{"sender", func(m *Message) { m.From.Address = "" }},
		{"recipients", func(m *Message) { m.To = nil }},
		{"body", func(m *Message) { m.Text = "" }},
		{"address syntax", func(m *Message) { m.To[0].Address = "broken" }},
		{"international mailbox", func(m *Message) { m.To[0].Address = "عمر@example.com" }},
		{"subject injection", func(m *Message) { m.Subject = "Hello\r\nBcc: bad@example.com" }},
		{"name injection", func(m *Message) { m.From.Name = "name\nBcc: bad@example.com" }},
		{"cc injection", func(m *Message) { m.Cc = []Address{{Address: "cc@example.com\r"}} }},
		{"bcc injection", func(m *Message) { m.Bcc = []Address{{Name: "x\x00", Address: "cc@example.com"}} }},
		{"reply injection", func(m *Message) { m.ReplyTo = []Address{{Address: "reply@example.com\n"}} }},
		{"invalid utf8", func(m *Message) { m.HTML = string([]byte{255}) }},
		{"reserved header", func(m *Message) { m.Headers = textproto.MIMEHeader{"bCC": {"bad@example.com"}} }},
		{"mime override", func(m *Message) { m.Headers = textproto.MIMEHeader{"Content-Type": {"text/html"}} }},
		{"routing override", func(m *Message) { m.Headers = textproto.MIMEHeader{"Resent-Bcc": {"bad@example.com"}} }},
		{"header name", func(m *Message) { m.Headers = textproto.MIMEHeader{"X Bad": {"x"}} }},
		{"header value", func(m *Message) { m.Headers = textproto.MIMEHeader{"X-Tag": {"x\r\nBcc: bad@example.com"}} }},
		{"header nul", func(m *Message) { m.Headers = textproto.MIMEHeader{"X-Tag": {"x\x00"}} }},
		{"filename", func(m *Message) { m.Attachments = []Attachment{{Filename: "bad\r\n.txt"}} }},
		{"media type", func(m *Message) { m.Attachments = []Attachment{{Filename: "file", ContentType: "not a type"}} }},
		{"message id", func(m *Message) { m.MessageID = "bad\r\nBcc: bad@example.com" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := validMessage()
			tc.change(&m)
			if err := m.Validate(); !errors.Is(err, ErrInvalidMessage) {
				t.Fatalf("got %v", err)
			}
		})
	}
	for _, m := range []Message{
		validMessage(),
		{From: Address{Address: "from@example.com"}, Bcc: []Address{{Address: "hidden@example.com"}}, HTML: "<p>Hi</p>"},
		{From: Address{Address: "from@example.com"}, Cc: []Address{{Address: "cc@example.com"}}, Attachments: []Attachment{{Filename: "empty.txt"}}},
	} {
		if err := m.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

// TestValidationErrorsDoNotExposeContent checks that malformed input is not echoed.
func TestValidationErrorsDoNotExposeContent(t *testing.T) {
	m := validMessage()
	m.Subject = "secret-code\r\n"
	if err := m.Validate(); err == nil || strings.Contains(err.Error(), "secret-code") {
		t.Fatalf("unsafe error: %v", err)
	}
}
