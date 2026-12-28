package store

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestNewPasswordLength(t *testing.T) {
	for _, test := range []struct {
		name     string
		password string
		valid    bool
	}{
		{name: "below minimum", password: strings.Repeat("a", 5)},
		{name: "minimum", password: strings.Repeat("a", 6), valid: true},
		{name: "maximum", password: strings.Repeat("a", 18), valid: true},
		{name: "above maximum", password: strings.Repeat("a", 19)},
		{name: "maximum with four byte characters", password: strings.Repeat("🔒", 18), valid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			hash, err := passwordHash(test.password)
			if !test.valid {
				if !errors.Is(err, ErrPasswordLength) {
					t.Fatalf("expected a password length error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(test.password)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
