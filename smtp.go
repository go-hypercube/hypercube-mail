package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"maps"
	"net"
	"net/smtp"
	"slices"
	"strconv"
	"time"
)

// SMTPOptions configures verified SMTP without acquiring connections.
type SMTPOptions struct {
	// Address is a server host:port. Username and Password optionally use AUTH PLAIN.
	Address, Username, Password string
	// ImplicitTLS negotiates TLS before the greeting; false requires STARTTLS.
	ImplicitTLS bool
	// TLSConfig optionally supplies trust roots and server name; verification is mandatory.
	TLSConfig *tls.Config
	// Timeout bounds the entire send; zero selects ten seconds.
	Timeout time.Duration
	// MaxMessageBytes caps encoded MIME; zero selects 25 MiB.
	MaxMessageBytes int64
	// DialContext optionally supplies a context-aware dialer. It must honor cancellation.
	DialContext func(context.Context, string, string) (net.Conn, error)
}

// SMTP owns immutable configuration and one short-lived connection per Send.
// It is concurrency safe and has no resources to close between sends.
type SMTP struct {
	// options is a private snapshot with defaults applied.
	options SMTPOptions
	// host is the parsed server hostname used by SMTP authentication.
	host string
}

// NewSMTP validates and snapshots options without contacting the SMTP server.
func NewSMTP(o SMTPOptions) (*SMTP, error) {
	host, port, err := net.SplitHostPort(o.Address)
	number, e := strconv.Atoi(port)
	if err != nil || e != nil || host == "" || number < 1 || number > 65535 || o.Timeout < 0 || o.MaxMessageBytes < 0 {
		return nil, fmt.Errorf("%w: SMTP address, timeout, or size", ErrInvalidOptions)
	}
	if o.Timeout == 0 {
		o.Timeout = 10 * time.Second
	}
	if o.MaxMessageBytes == 0 {
		o.MaxMessageBytes = 25 << 20
	}
	if o.DialContext == nil {
		o.DialContext = (&net.Dialer{}).DialContext
	}
	if o.TLSConfig == nil {
		o.TLSConfig = &tls.Config{}
	} else {
		o.TLSConfig = o.TLSConfig.Clone()
		if o.TLSConfig.RootCAs != nil {
			o.TLSConfig.RootCAs = o.TLSConfig.RootCAs.Clone()
		}
	}
	cfg := o.TLSConfig
	// tls.Config.Clone is shallow. Copy configuration containers; callbacks,
	// caches and callbacks remain borrowed and concurrency safe; private keys and
	// certificate contents remain borrowed and immutable.
	cfg.NextProtos = slices.Clone(cfg.NextProtos)
	cfg.CipherSuites = slices.Clone(cfg.CipherSuites)
	cfg.CurvePreferences = slices.Clone(cfg.CurvePreferences)
	cfg.Certificates = slices.Clone(cfg.Certificates)
	//nolint:staticcheck // Snapshot even deprecated caller-supplied mutable configuration.
	cfg.NameToCertificate = maps.Clone(cfg.NameToCertificate)
	cfg.EncryptedClientHelloConfigList = slices.Clone(cfg.EncryptedClientHelloConfigList)
	cfg.EncryptedClientHelloKeys = slices.Clone(cfg.EncryptedClientHelloKeys)
	for i := range cfg.EncryptedClientHelloKeys {
		cfg.EncryptedClientHelloKeys[i].Config = slices.Clone(cfg.EncryptedClientHelloKeys[i].Config)
		cfg.EncryptedClientHelloKeys[i].PrivateKey = slices.Clone(cfg.EncryptedClientHelloKeys[i].PrivateKey)
	}
	if cfg.ClientCAs != nil {
		cfg.ClientCAs = cfg.ClientCAs.Clone()
	}
	if cfg.InsecureSkipVerify || cfg.MinVersion != 0 && cfg.MinVersion < tls.VersionTLS12 || cfg.MaxVersion != 0 && cfg.MaxVersion < tls.VersionTLS12 {
		return nil, fmt.Errorf("%w: verified TLS 1.2 or later required", ErrInvalidOptions)
	}
	if cfg.MinVersion == 0 {
		cfg.MinVersion = tls.VersionTLS12
	}
	if cfg.ServerName == "" {
		cfg.ServerName = host
	}
	return &SMTP{options: o, host: host}, nil
}

// Send validates and encodes before connecting, then submits mail synchronously.
// Positive DATA acknowledgment is success even when subsequent QUIT fails.
func (s *SMTP) Send(ctx context.Context, m Message) error {
	ctx, cancel := context.WithTimeout(ctx, s.options.Timeout)
	defer cancel()
	wire, err := encodeMessage(ctx, m, s.options.MaxMessageBytes)
	if err != nil {
		return err
	}
	conn, err := s.options.DialContext(ctx, "tcp", s.options.Address)
	if err != nil {
		return smtpError(ctx, "connect", err)
	}
	defer func() { _ = conn.Close() }()
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = conn.Close(); close(finished) })
	defer func() {
		if !stop() {
			<-finished
		}
	}()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return smtpError(ctx, "deadline", err)
	}
	connection := conn
	if s.options.ImplicitTLS {
		tc := tls.Client(conn, s.options.TLSConfig)
		if err := tc.HandshakeContext(ctx); err != nil {
			return smtpError(ctx, "TLS", err)
		}
		connection = tc
	}
	client, err := smtp.NewClient(connection, s.host)
	if err != nil {
		return smtpError(ctx, "greeting", err)
	}
	// Closing the raw connection also terminates TLS and the text protocol.
	if err := client.Hello("localhost"); err != nil {
		return smtpError(ctx, "hello", err)
	}
	if !s.options.ImplicitTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("mail SMTP: STARTTLS required")
		}
		if err := client.StartTLS(s.options.TLSConfig); err != nil {
			return smtpError(ctx, "TLS", err)
		}
	}
	if s.options.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", s.options.Username, s.options.Password, s.host)); err != nil {
			return smtpError(ctx, "authentication", err)
		}
	}
	if err := client.Mail(envelopeAddress(m.From)); err != nil {
		return smtpError(ctx, "sender", err)
	}
	seen := map[string]bool{}
	for _, group := range [][]Address{m.To, m.Cc, m.Bcc} {
		for _, a := range group {
			address := envelopeAddress(a)
			if seen[address] {
				continue
			}
			seen[address] = true
			if err := client.Rcpt(address); err != nil {
				return smtpError(ctx, "recipient", err)
			}
		}
	}
	w, err := client.Data()
	if err != nil {
		return smtpError(ctx, "DATA", err)
	}
	if _, err := io.Copy(w, bytes.NewReader(wire)); err != nil {
		return smtpError(ctx, "body", err)
	}
	if err := w.Close(); err != nil {
		return smtpError(ctx, "acknowledgment", err)
	}
	_ = client.Quit()
	return nil
}

// smtpError preserves context identity even when cancellation surfaces as socket I/O.
func smtpError(ctx context.Context, stage string, err error) error {
	if cause := ctx.Err(); cause != nil {
		err = cause
	} else if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
		err = context.DeadlineExceeded
	}
	return fmt.Errorf("mail SMTP %s: %w", stage, err)
}
