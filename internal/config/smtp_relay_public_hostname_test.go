// Copyright (c) 2026 Jonas Kaninda.
//
// This file is part of Posta.
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"os"
	"testing"
)

// The public relay hostname defaults to "" (no public endpoint advertised),
// and POSTA_SMTP_RELAY_PUBLIC_HOSTNAME is parsed with whitespace trimmed and
// casing normalized — display metadata must render/compare consistently.
func TestSMTPRelayPublicHostname(t *testing.T) {
	t.Run("defaults to empty", func(t *testing.T) {
		t.Setenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME", "")
		_ = os.Unsetenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME")
		cfg := New()
		if cfg.SMTPRelayPublicHostname != "" {
			t.Fatalf("unset public hostname = %q, want \"\"", cfg.SMTPRelayPublicHostname)
		}
	})

	t.Run("env value is lowercased and trimmed", func(t *testing.T) {
		t.Setenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME", "  Smtp.Example.COM  ")
		cfg := New()
		if cfg.SMTPRelayPublicHostname != "smtp.example.com" {
			t.Fatalf("public hostname = %q, want %q", cfg.SMTPRelayPublicHostname, "smtp.example.com")
		}
	})

	t.Run("whitespace-only value stays empty", func(t *testing.T) {
		t.Setenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME", "   ")
		cfg := New()
		if cfg.SMTPRelayPublicHostname != "" {
			t.Fatalf("whitespace-only public hostname = %q, want \"\"", cfg.SMTPRelayPublicHostname)
		}
	})

	// The internal hostname is unaffected by the public one.
	t.Run("internal hostname keeps its own default", func(t *testing.T) {
		t.Setenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME", "  Smtp.Example.COM  ")
		cfg := New()
		if cfg.SMTPRelayHostname != "posta.local" {
			t.Fatalf("internal hostname = %q, want posta.local", cfg.SMTPRelayHostname)
		}
	})
}
