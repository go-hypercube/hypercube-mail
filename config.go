package mail

import (
	"fmt"
	netmail "net/mail"
	"strconv"
	"time"

	"github.com/go-hypercube/go-hypercube/config"
)

// OptionsFromConfig reads MAIL_* options and constructs SMTP without connecting.
// MAIL_FROM and MAIL_SMTP_ADDRESS are required. TLS roots and template filesystems
// are configured through typed options. No AUTH_* settings are read.
func OptionsFromConfig(c config.Config) (Options, error) {
	o := DefaultOptions()
	if nilValue(c) {
		return o, fmt.Errorf("%w: configuration required", ErrInvalidOptions)
	}
	if err := config.Require(c, "MAIL_FROM", "MAIL_SMTP_ADDRESS"); err != nil {
		return o, fmt.Errorf("%w: %w", ErrInvalidOptions, err)
	}
	from, err := netmail.ParseAddress(c.ReadString("MAIL_FROM"))
	if err != nil || !safeHeaderValue(c.ReadString("MAIL_FROM")) || !validAddress(*from) {
		return o, fmt.Errorf("%w: MAIL_FROM", ErrInvalidOptions)
	}
	o.From = *from
	if value, ok := c.Lookup("MAIL_TIMEOUT"); ok {
		d, err := time.ParseDuration(value)
		if err != nil || d <= 0 {
			return o, fmt.Errorf("%w: MAIL_TIMEOUT must be a positive duration", ErrInvalidOptions)
		}
		o.Timeout = d
	}
	smtpOptions := SMTPOptions{Address: c.ReadString("MAIL_SMTP_ADDRESS"), Username: c.ReadString("MAIL_SMTP_USERNAME"), Password: c.ReadString("MAIL_SMTP_PASSWORD"), Timeout: o.Timeout}
	if value, ok := c.Lookup("MAIL_SMTP_IMPLICIT_TLS"); ok {
		b, err := strconv.ParseBool(value)
		if err != nil {
			return o, fmt.Errorf("%w: MAIL_SMTP_IMPLICIT_TLS", ErrInvalidOptions)
		}
		smtpOptions.ImplicitTLS = b
	}
	if value, ok := c.Lookup("MAIL_MAX_MESSAGE_BYTES"); ok {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 {
			return o, fmt.Errorf("%w: MAIL_MAX_MESSAGE_BYTES must be positive", ErrInvalidOptions)
		}
		smtpOptions.MaxMessageBytes = n
	}
	sender, err := NewSMTP(smtpOptions)
	if err != nil {
		return o, fmt.Errorf("MAIL_SMTP_ADDRESS: %w", err)
	}
	o.Transport = sender
	return o, nil
}
