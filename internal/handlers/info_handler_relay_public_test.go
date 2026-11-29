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

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/jkaninda/okapi"
)

// The /info relay_public_available flag gates the dashboard's "public"
// connection-type option: true only when the relay is enabled AND a public
// hostname is configured. Same harness as TestInfoFeatureFlags.
func TestInfoRelayPublicAvailable(t *testing.T) {
	o := okapi.NewTestServer(t)
	o.Get("/info", Info)

	request := func() AppInfo {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/info", nil)
		rec := httptest.NewRecorder()
		o.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /info = %d: %s", rec.Code, rec.Body.String())
		}
		var res struct {
			Success bool    `json:"success"`
			Data    AppInfo `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !res.Success {
			t.Fatalf("expected success envelope, got %s", rec.Body.String())
		}
		return res.Data
	}

	// Defensive unset so an operator-exported variable cannot skew the matrix.
	t.Setenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME", "")
	_ = os.Unsetenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME")

	t.Run("relay disabled with a hostname stays false", func(t *testing.T) {
		t.Setenv("POSTA_SMTP_RELAY_ENABLED", "false")
		t.Setenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME", "smtp.public.example")
		info := request()
		if info.Features.RelayPublicAvailable {
			t.Fatal("relay_public_available must be false while the relay is disabled")
		}
		if info.Features.RelayEnabled {
			t.Fatal("relay_enabled must follow POSTA_SMTP_RELAY_ENABLED=false")
		}
	})

	t.Run("relay enabled without a hostname stays false", func(t *testing.T) {
		t.Setenv("POSTA_SMTP_RELAY_ENABLED", "true")
		t.Setenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME", "")
		_ = os.Unsetenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME")
		info := request()
		if !info.Features.RelayEnabled {
			t.Fatal("relay_enabled must follow POSTA_SMTP_RELAY_ENABLED=true")
		}
		if info.Features.RelayPublicAvailable {
			t.Fatal("relay_public_available must be false without a configured public hostname")
		}
	})

	t.Run("relay enabled with a hostname is true", func(t *testing.T) {
		t.Setenv("POSTA_SMTP_RELAY_ENABLED", "true")
		// The config load normalizes casing/whitespace; the flag only needs
		// non-empty, so the raw value suffices.
		t.Setenv("POSTA_SMTP_RELAY_PUBLIC_HOSTNAME", "  SMTP.Public.Example  ")
		info := request()
		if !info.Features.RelayPublicAvailable {
			t.Fatal("relay_public_available must be true with the relay on and a public hostname set")
		}
	})

	t.Run("flag is false by default", func(t *testing.T) {
		t.Setenv("POSTA_SMTP_RELAY_ENABLED", "")
		_ = os.Unsetenv("POSTA_SMTP_RELAY_ENABLED")
		info := request()
		if info.Features.RelayPublicAvailable {
			t.Fatal("relay_public_available must default to false")
		}
	})
}
