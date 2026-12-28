package main

import (
	"testing"
	"time"

	"github.com/go-hypercube/go-hypercube/config"
)

// TestExplicitSettings maps example values and rejects malformed durations.
func TestExplicitSettings(t *testing.T) {
	c, err := config.NewEnvConfigFromString("MAIL_FROM=reports@example.com\nMAIL_SMTP_ADDRESS=smtp.example.com:587\nMAIL_TIMEOUT=3s")
	if err != nil {
		t.Fatal(err)
	}
	o, err := mailOptions(c)
	if err != nil || o.Timeout != 3*time.Second || o.Transport == nil {
		t.Fatal(o, err)
	}
	c, err = config.NewEnvConfigFromString("MAIL_FROM=reports@example.com\nMAIL_SMTP_ADDRESS=smtp.example.com:587\nMAIL_TIMEOUT=3s\nMAIL_TIMEOUT=bad")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = mailOptions(c); err == nil {
		t.Fatal("accepted malformed timeout")
	}
}
