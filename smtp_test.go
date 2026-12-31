package mail

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// smtpCertificate creates a private trust anchor with configurable expiry.
func smtpCertificate(t *testing.T, expired bool) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "smtp.example.com"}, DNSNames: []string{"smtp.example.com"}, NotBefore: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IsCA: true, BasicConstraintsValid: true}
	if expired {
		cert.NotAfter = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

// smtpSession captures commands and DATA for deterministic protocol assertions.
type smtpSession struct {
	commands []string
	data     []byte
	err      error
}

// smtpPeer supplies a scripted SMTP peer over an in-memory connection.
func smtpPeer(conn net.Conn, cert tls.Certificate, implicit, startTLS bool, reject string, pause func(string) bool) smtpSession {
	defer func() { _ = conn.Close() }()
	result := smtpSession{}
	if implicit {
		if pause != nil && pause("TLS") {
			return result
		}
		secured := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
		if err := secured.Handshake(); err != nil {
			result.err = err
			return result
		}
		conn = secured
	}
	p := textproto.NewConn(conn)
	if pause != nil && pause("greeting") {
		return result
	}
	if err := p.PrintfLine("220 smtp.example.com ready"); err != nil {
		result.err = err
		return result
	}
	secured := implicit
	for {
		line, err := p.ReadLine()
		if err != nil {
			result.err = err
			return result
		}
		result.commands = append(result.commands, line)
		verb, _, _ := strings.Cut(line, " ")
		if pause != nil && pause(verb) {
			return result
		}
		var reply string
		switch verb {
		case "EHLO":
			reply = "250-smtp.example.com\r\n250-AUTH PLAIN\r\n250 OK"
			if startTLS && !secured {
				reply = "250-smtp.example.com\r\n250-STARTTLS\r\n250 OK"
			}
		case "HELO":
			reply = "250 OK"
		case "STARTTLS":
			if err := p.PrintfLine("220 begin TLS"); err != nil {
				result.err = err
				return result
			}
			if pause != nil && pause("TLS") {
				return result
			}
			tc := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
			if err := tc.Handshake(); err != nil {
				result.err = err
				return result
			}
			conn = tc
			p = textproto.NewConn(conn)
			secured = true
			continue
		case "AUTH":
			reply = "235 authenticated"
		case "MAIL", "RCPT":
			reply = "250 OK"
		case "DATA":
			if reject == "DATA" {
				reply = "554 rejected"
				break
			}
			if err := p.PrintfLine("354 send data"); err != nil {
				result.err = err
				return result
			}
			if pause != nil && pause("body") {
				return result
			}
			result.data, err = io.ReadAll(p.DotReader())
			if err != nil {
				result.err = err
				return result
			}
			if pause != nil && pause("acknowledgment") {
				return result
			}
			reply = "250 accepted"
			if reject == "ACK" {
				reply = "554 rejected"
			}
		case "QUIT":
			if reject == "QUIT" {
				return result
			}
			_ = p.PrintfLine("221 bye")
			return result
		default:
			reply = "500 unknown"
		}
		if verb == reject {
			reply = "550 rejected"
		}
		if err := p.PrintfLine("%s", reply); err != nil {
			result.err = err
			return result
		}
	}
}

// TestSMTPVerifiedDeliveryAndRejections checks both TLS modes and submission stages.
func TestSMTPVerifiedDeliveryAndRejections(t *testing.T) {
	cert, roots := smtpCertificate(t, false)
	for _, implicit := range []bool{false, true} {
		for _, reject := range []string{"", "MAIL", "RCPT", "DATA", "ACK", "QUIT"} {
			t.Run(stringMode(implicit)+reject, func(t *testing.T) {
				client, server := bufferedPair(t)
				done := make(chan smtpSession, 1)
				go func() { done <- smtpPeer(server, cert, implicit, true, reject, nil) }()
				s, err := NewSMTP(SMTPOptions{Address: "smtp.example.com:587", Username: "user", Password: "password", ImplicitTLS: implicit, TLSConfig: &tls.Config{RootCAs: roots}, DialContext: func(context.Context, string, string) (net.Conn, error) { return client, nil }})
				if err != nil {
					t.Fatal(err)
				}
				m := validMessage()
				m.Cc = []Address{{Address: "cc@example.com"}}
				m.Bcc = []Address{{Address: "hidden@example.com"}, m.To[0]}
				err = s.Send(t.Context(), m)
				result := <-done
				if want := reject != "" && reject != "QUIT"; (err != nil) != want {
					t.Fatalf("send error %v, want failure %v", err, want)
				}
				commands := strings.Join(result.commands, "\n")
				if reject == "" || reject == "QUIT" {
					if strings.Count(commands, "RCPT TO:") != 3 || !strings.Contains(commands, "hidden@example.com") || strings.Contains(string(result.data), "Bcc:") || !strings.Contains(commands, "AUTH PLAIN") {
						t.Fatalf("session: %+v", result)
					}
				}
				if (reject == "MAIL" || reject == "RCPT") && len(result.data) != 0 {
					t.Fatal("DATA after rejection")
				}
			})
		}
	}
}

// stringMode names TLS-mode subtests.
func stringMode(implicit bool) string {
	if implicit {
		return "implicit/"
	}
	return "starttls/"
}

// TestSMTPRejectsUnverifiedTLS ensures credentials never precede successful verification.
func TestSMTPRejectsUnverifiedTLS(t *testing.T) {
	for _, tc := range []string{"untrusted", "hostname", "expired", "missing STARTTLS"} {
		t.Run(tc, func(t *testing.T) {
			cert, roots := smtpCertificate(t, tc == "expired")
			cfg := &tls.Config{RootCAs: roots}
			if tc == "untrusted" {
				cfg.RootCAs = x509.NewCertPool()
			}
			if tc == "hostname" {
				cfg.ServerName = "wrong.example.com"
			}
			client, server := bufferedPair(t)
			done := make(chan smtpSession, 1)
			go func() { done <- smtpPeer(server, cert, false, tc != "missing STARTTLS", "", nil) }()
			s, err := NewSMTP(SMTPOptions{Address: "smtp.example.com:587", Username: "user", Password: "secret", TLSConfig: cfg, DialContext: func(context.Context, string, string) (net.Conn, error) { return client, nil }})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.Send(t.Context(), validMessage()); err == nil {
				t.Fatal("unverified connection accepted")
			}
			result := <-done
			for _, line := range result.commands {
				if strings.HasPrefix(line, "AUTH") || strings.HasPrefix(line, "MAIL") {
					t.Fatal("credentials or envelope sent before TLS", line)
				}
			}
		})
	}
}

// TestSMTPTimeoutCancellationAndPreflight avoids wall-clock waits using virtual time.
func TestSMTPTimeoutCancellationAndPreflight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, caller := range []time.Duration{0, 2 * time.Second, 30 * time.Second} {
			ctx := t.Context()
			var cancel context.CancelFunc = func() {}
			if caller != 0 {
				ctx, cancel = context.WithTimeout(ctx, caller)
			}
			var deadline time.Time
			s, err := NewSMTP(SMTPOptions{Address: "smtp.example.com:587", DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				deadline, _ = ctx.Deadline()
				<-ctx.Done()
				return nil, ctx.Err()
			}})
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			err = s.Send(ctx, validMessage())
			cancel()
			want := 10 * time.Second
			if caller > 0 && caller < want {
				want = caller
			}
			if !errors.Is(err, context.DeadlineExceeded) || deadline.Sub(start) != want || time.Since(start) != want {
				t.Fatalf("deadline %v, elapsed %v: %v", deadline.Sub(start), time.Since(start), err)
			}
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	called := false
	s, err := NewSMTP(SMTPOptions{Address: "smtp.example.com:587", MaxMessageBytes: 1, DialContext: func(context.Context, string, string) (net.Conn, error) {
		called = true
		return nil, errors.New("unexpected dial")
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Send(ctx, validMessage()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = s.Send(t.Context(), validMessage()); !errors.Is(err, ErrMessageTooLarge) || called {
		t.Fatalf("preflight: called %v, error %v", called, err)
	}
}

// TestSMTPCancelBlockedGreeting proves cancellation closes an established connection.
func TestSMTPCancelBlockedGreeting(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	entered := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s, err := NewSMTP(SMTPOptions{Address: "smtp.example.com:587", DialContext: func(context.Context, string, string) (net.Conn, error) { close(entered); return client, nil }})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Send(ctx, validMessage()) }()
	<-entered
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := server.Write([]byte("220 late\r\n")); err == nil {
		t.Fatal("connection remained open")
	}
}

// TestSMTPCancellationAtProtocolPhases proves cancellation interrupts every
// established-connection phase without depending on elapsed wall-clock time.
func TestSMTPCancellationAtProtocolPhases(t *testing.T) {
	cert, roots := smtpCertificate(t, false)
	for _, implicit := range []bool{false, true} {
		for _, phase := range []string{"greeting", "TLS", "AUTH", "MAIL", "RCPT", "DATA", "body", "acknowledgment", "QUIT"} {
			t.Run(stringMode(implicit)+phase, func(t *testing.T) {
				bounded, stop := context.WithTimeout(t.Context(), 5*time.Second)
				defer stop()
				ctx, cancel := context.WithCancel(bounded)
				defer cancel()
				client, server := bufferedPair(t)
				entered := make(chan struct{})
				peerDone := make(chan smtpSession, 1)
				releasePeer := make(chan struct{})
				go func() {
					peerDone <- smtpPeer(server, cert, implicit, true, "", func(current string) bool {
						if current != phase {
							return false
						}
						close(entered)
						<-ctx.Done()
						// Keep the peer open until Send observes its own cancellation.
						<-releasePeer
						return true
					})
				}()
				s, err := NewSMTP(SMTPOptions{Address: "smtp.example.com:587", Username: "user", Password: "secret", ImplicitTLS: implicit, TLSConfig: &tls.Config{RootCAs: roots}, DialContext: func(context.Context, string, string) (net.Conn, error) { return client, nil }})
				if err != nil {
					t.Fatal(err)
				}
				m := validMessage()
				if phase == "body" {
					m.Text = strings.Repeat("x", 2<<20)
				}
				done := make(chan error, 1)
				go func() { done <- s.Send(ctx, m) }()
				select {
				case <-entered:
				case <-bounded.Done():
					t.Fatal("SMTP did not reach controlled phase")
				case err := <-done:
					t.Fatalf("SMTP returned before phase: %v", err)
				}
				cancel()
				err = <-done
				close(releasePeer)
				<-peerDone
				if phase == "QUIT" {
					if err != nil {
						t.Fatalf("accepted message became a failure: %v", err)
					}
				} else if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation lost: %v", err)
				}
			})
		}
	}
}

// TestSMTPOptions rejects insecure settings and isolates caller configuration.
func TestSMTPOptions(t *testing.T) {
	for _, o := range []SMTPOptions{{}, {Address: "missing-port"}, {Address: "smtp.example.com:0"}, {Address: "smtp.example.com:587", Timeout: -1}, {Address: "smtp.example.com:587", MaxMessageBytes: -1}, {Address: "smtp.example.com:587", TLSConfig: &tls.Config{InsecureSkipVerify: true}}, {Address: "smtp.example.com:587", TLSConfig: &tls.Config{MinVersion: tls.VersionTLS10}}} {
		if _, err := NewSMTP(o); !errors.Is(err, ErrInvalidOptions) {
			t.Fatal(err)
		}
	}
	cfg := &tls.Config{ServerName: "smtp.example.com", RootCAs: x509.NewCertPool()}
	s, err := NewSMTP(SMTPOptions{Address: "smtp.example.com:587", TLSConfig: cfg})
	if err != nil {
		t.Fatal(err)
	}
	cfg.ServerName = "changed"
	if s.options.TLSConfig.ServerName != "smtp.example.com" || s.options.TLSConfig.RootCAs == cfg.RootCAs {
		t.Fatal("caller TLS config retained")
	}
}

// bufferedConn adds a bounded write queue to a pipe, modeling socket buffering.
// Close joins the owned forwarding goroutine, including after handshake errors.
type bufferedConn struct {
	net.Conn
	writes chan []byte
	closed chan struct{}
	done   chan struct{}
	once   sync.Once
}

// bufferedPair supports real TLS without listening sockets or unbuffered alert deadlocks.
func bufferedPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	wrap := func(c net.Conn) *bufferedConn {
		result := &bufferedConn{Conn: c, writes: make(chan []byte, 16), closed: make(chan struct{}), done: make(chan struct{})}
		go func() {
			defer close(result.done)
			for {
				select {
				case <-result.closed:
					return
				case data := <-result.writes:
					if _, err := c.Write(data); err != nil {
						result.shutdown()
						return
					}
				}
			}
		}()
		return result
	}
	ca, cb := wrap(a), wrap(b)
	t.Cleanup(func() { _ = ca.Close(); _ = cb.Close() })
	return ca, cb
}

// Write queues an independent copy and unblocks when the connection closes.
func (c *bufferedConn) Write(data []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	default:
	}
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	case c.writes <- append([]byte(nil), data...):
		return len(data), nil
	}
}

// shutdown releases the pipe and wakes both queued writers and the forwarding worker.
func (c *bufferedConn) shutdown() { c.once.Do(func() { _ = c.Conn.Close(); close(c.closed) }) }

// Close releases the connection and joins its owned worker.
func (c *bufferedConn) Close() error { c.shutdown(); <-c.done; return nil }
