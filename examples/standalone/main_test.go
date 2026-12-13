package main

import "testing"

// TestStandaloneReport renders and records complete mail in both example locales.
func TestStandaloneReport(t *testing.T) {
	for _, locale := range []string{"en", "ar"} {
		t.Run(locale, func(t *testing.T) {
			if err := run(t.Context(), false, locale); err != nil {
				t.Fatal(err)
			}
		})
	}
}
