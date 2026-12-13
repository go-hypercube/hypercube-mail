// Package mail provides synchronous mail delivery and independently usable
// rendering. Transports must honor context cancellation and be concurrency safe.
package mail

import (
	"context"
	"errors"
	"fmt"
	"mime"
	netmail "net/mail"
	"net/textproto"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	// ErrInvalidOptions identifies rejected service or transport configuration.
	ErrInvalidOptions = errors.New("mail: invalid options")
	// ErrInvalidMessage identifies invalid message metadata or content.
	ErrInvalidMessage = errors.New("mail: invalid message")
	// ErrMessageTooLarge identifies a message exceeding the transport's encoded limit.
	ErrMessageTooLarge = errors.New("mail: message too large")
	// ErrInvalidTemplate identifies an invalid rendering request.
	ErrInvalidTemplate = errors.New("mail: invalid template")
	// ErrTemplateNotFound identifies a template absent from the effective filesystems.
	ErrTemplateNotFound = errors.New("mail: template not found")
)

// Address is a mailbox with an optional UTF-8 display name and ASCII addr-spec.
type Address = netmail.Address

// Attachment is a byte-backed attachment. Keep Data unchanged until Send returns.
type Attachment struct {
	// Filename is the displayed, nonempty attachment filename.
	Filename string
	// ContentType is a MIME media type; empty selects application/octet-stream.
	ContentType string
	// Data contains the payload, including an optionally empty file.
	Data []byte
}

// Message is fully rendered mail. Callers own its slices, headers, and bytes;
// keep them unchanged until Send returns. Production transports must not retain them.
type Message struct {
	// From is the visible sender and SMTP envelope sender.
	From Address
	// To, Cc, and Bcc receive delivery. Bcc is never serialized into headers.
	To, Cc, Bcc []Address
	// ReplyTo lists reply destinations, independent of the delivery envelope.
	ReplyTo []Address
	// Subject, Text, and HTML are UTF-8 content. HTML is already authored HTML.
	Subject, Text, HTML string
	// Headers adds ASCII extension headers; owned and routing headers are forbidden.
	Headers textproto.MIMEHeader
	// Attachments contains byte-backed, regular (not inline) attachments.
	Attachments []Attachment
	// Date selects the message date; zero selects the current time.
	Date time.Time
	// MessageID is an angle-bracketed ASCII identifier; empty generates one.
	MessageID string
}

// Transport synchronously submits mail. Implementations must be concurrency safe,
// honor cancellation, and not mutate or retain the message after returning.
type Transport interface {
	// Send submits a validated message without automatic retries. An error before
	// acknowledgment may leave delivery status uncertain.
	Send(context.Context, Message) error
}

// TransportFunc adapts a concurrency-safe function to Transport.
type TransportFunc func(context.Context, Message) error

// Send invokes the wrapped function synchronously.
func (f TransportFunc) Send(ctx context.Context, m Message) error { return f(ctx, m) }

// Validate checks content and raw metadata before encoding, without mutating m.
func (m Message) Validate() error {
	if !validAddress(m.From) {
		return fmt.Errorf("%w: sender", ErrInvalidMessage)
	}
	if len(m.To)+len(m.Cc)+len(m.Bcc) == 0 {
		return fmt.Errorf("%w: recipients required", ErrInvalidMessage)
	}
	for _, group := range [][]Address{m.To, m.Cc, m.Bcc, m.ReplyTo} {
		for _, address := range group {
			if !validAddress(address) {
				return fmt.Errorf("%w: recipient or reply address", ErrInvalidMessage)
			}
		}
	}
	if m.Text == "" && m.HTML == "" && len(m.Attachments) == 0 {
		return fmt.Errorf("%w: content required", ErrInvalidMessage)
	}
	if !safeHeaderValue(m.Subject) || !utf8.ValidString(m.Text) || !utf8.ValidString(m.HTML) {
		return fmt.Errorf("%w: content encoding or subject", ErrInvalidMessage)
	}
	if m.MessageID != "" && !validMessageID(m.MessageID) {
		return fmt.Errorf("%w: message identifier", ErrInvalidMessage)
	}
	if !m.Date.IsZero() && (m.Date.Year() < 1900 || m.Date.Year() > 9999) {
		return fmt.Errorf("%w: date", ErrInvalidMessage)
	}
	for name, values := range m.Headers {
		if !validHeaderName(name) || ownedHeader(name) {
			return fmt.Errorf("%w: extension header name", ErrInvalidMessage)
		}
		for _, value := range values {
			if !safeHeaderValue(value) || !ascii(value) {
				return fmt.Errorf("%w: extension header value", ErrInvalidMessage)
			}
		}
	}
	for _, a := range m.Attachments {
		if a.Filename == "" || !safeHeaderValue(a.Filename) {
			return fmt.Errorf("%w: attachment filename", ErrInvalidMessage)
		}
		if a.ContentType != "" {
			media, _, err := mime.ParseMediaType(a.ContentType)
			if err != nil || !strings.Contains(media, "/") || !ascii(a.ContentType) || !safeHeaderValue(a.ContentType) || len("Content-Type: ")+len(a.ContentType) > 998 {
				return fmt.Errorf("%w: attachment media type", ErrInvalidMessage)
			}
		}
	}
	return nil
}

// validAddress accepts one ASCII mailbox and a safe UTF-8 display name.
func validAddress(a Address) bool {
	_, ok := canonicalAddress(a)
	return ok
}

// canonicalAddress accepts quoted addr-specs and net/mail's decoded local parts.
// Display names belong in Name, rather than inside the Address field.
func canonicalAddress(a Address) (Address, bool) {
	if !safeHeaderValue(a.Name) || !safeHeaderValue(a.Address) || !ascii(a.Address) {
		return Address{}, false
	}
	parsed, err := netmail.ParseAddress(a.Address)
	if err != nil {
		bare := Address{Address: a.Address}
		parsed, err = netmail.ParseAddress(bare.String())
	}
	if err != nil || parsed.Name != "" || !strings.Contains(parsed.Address, "@") {
		return Address{}, false
	}
	return Address{Name: a.Name, Address: parsed.Address}, true
}

// addressHeader formats a validated canonical mailbox, quoting its local part.
func addressHeader(a Address) string {
	canonical, _ := canonicalAddress(a)
	return canonical.String()
}

// envelopeAddress returns a validated addr-spec without surrounding angle brackets.
func envelopeAddress(a Address) string {
	canonical, _ := canonicalAddress(a)
	canonical.Name = ""
	formatted := canonical.String()
	return formatted[1 : len(formatted)-1]
}

// safeHeaderValue rejects control characters other than horizontal tab.
func safeHeaderValue(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r == 127 || r < 32 && r != '\t' {
			return false
		}
	}
	return true
}

// ascii reports whether all bytes belong to the ASCII character set.
func ascii(value string) bool {
	for i := range len(value) {
		if value[i] >= 128 {
			return false
		}
	}
	return true
}

// validHeaderName checks the RFC field-name character range.
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		if name[i] < 33 || name[i] > 126 || name[i] == ':' {
			return false
		}
	}
	return true
}

// ownedHeader reserves serialization, envelope, and trace metadata.
func ownedHeader(name string) bool {
	name = strings.ToLower(name)
	if strings.HasPrefix(name, "content-") || strings.HasPrefix(name, "resent-") {
		return true
	}
	switch name {
	case "from", "sender", "to", "cc", "bcc", "reply-to", "date", "message-id", "subject", "mime-version", "return-path", "received":
		return true
	}
	return false
}

// validMessageID accepts a conservative dot-atom identifier with an ASCII domain.
func validMessageID(value string) bool {
	if len(value) < 5 || value[0] != '<' || value[len(value)-1] != '>' || !ascii(value) {
		return false
	}
	inner := value[1 : len(value)-1]
	if strings.Count(inner, "@") != 1 {
		return false
	}
	left, right, _ := strings.Cut(inner, "@")
	return dotAtom(left) && dotAtom(right)
}

// dotAtom checks nonempty RFC atext atoms separated by single dots.
func dotAtom(value string) bool {
	if value == "" || value[0] == '.' || value[len(value)-1] == '.' || strings.Contains(value, "..") {
		return false
	}
	for _, r := range value {
		if r == '.' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("!#$%&'*+-/=?^_`{|}~", r) {
			continue
		}
		return false
	}
	return true
}
