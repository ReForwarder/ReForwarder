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
	"path/filepath"
	"strings"
	"testing"

	"github.com/goposta/posta/internal/config"
	"github.com/goposta/posta/internal/middlewares"
	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/services/eventbus"
	"github.com/goposta/posta/internal/services/smtprelay"
	"github.com/goposta/posta/internal/storage"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
	"gorm.io/gorm"
)

// smtpCredentialScope plays the auth+workspace middleware: the SMTP-credential
// create flow reads only user_id / workspace_id / workspace_role from the
// request context (helper.go getScope / requireEdit), which the production
// middlewares set as plain ints and strings.
var smtpCredentialScope okapi.Middleware = func(c *okapi.Context) error {
	c.Set(middlewares.CtxUserID, 7)
	c.Set(middlewares.CtxWorkspaceID, 3)
	c.Set(middlewares.CtxWorkspaceRole, string(models.WorkspaceRoleAdmin))
	return c.Next()
}

// newSMTPCredentialTestServer wires the credential-create route over a temp
// SQLite database with the given relay display hostnames.
func newSMTPCredentialTestServer(t *testing.T, relayHostname, publicHostname string) (*okapi.TestServer, *gorm.DB) {
	t.Helper()
	db, err := storage.ConnectSQLite(filepath.Join(t.TempDir(), "smtp_creds.db"))
	if err != nil {
		t.Fatalf("connect sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.SMTPCredential{}, &models.Event{}); err != nil {
		t.Fatalf("migrate smtp_credentials/events: %v", err)
	}
	repo := repositories.NewSMTPCredentialRepository(db)
	h := NewSMTPCredentialHandler(
		smtprelay.NewCredentialService(repo),
		repo,
		&config.Config{
			SMTPRelayHostname:       relayHostname,
			SMTPRelayPublicHostname: publicHostname,
			SMTPRelayPort:           2526,
			SMTPRelayTLSMode:        "none",
		},
		audit.NewLogger(eventbus.New(repositories.NewEventRepository(db))),
	)
	o := okapi.NewTestServer(t)
	g := o.Group("/workspaces/current", smtpCredentialScope)
	g.Post("/smtp/credentials", okapi.H(h.Create))
	return o, db
}

func smtpCreateRequest(t *testing.T, o *okapi.TestServer, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/workspaces/current/smtp/credentials", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}

type smtpCreateResponse struct {
	Success bool `json:"success"`
	Data    struct {
		ID         uint   `json:"id"`
		Username   string `json:"username"`
		Password   string `json:"password"`
		Host       string `json:"host"`
		Port       int    `json:"port"`
		Encryption string `json:"encryption"`
	} `json:"data"`
}

func smtpDecodeCreate(t *testing.T, rec *httptest.ResponseRecorder) smtpCreateResponse {
	t.Helper()
	var res smtpCreateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode create response %s: %v", rec.Body.String(), err)
	}
	return res
}

// The create flow picks the displayed host from the credential's connection
// type: empty/internal shows the internal relay hostname, public shows the
// public endpoint (and is refused when none is configured). The type persists
// on the row; the port and encryption are connection-type independent.
func TestSMTPCredentialCreateConnectionTypeHost(t *testing.T) {
	const internalHost = "relay.internal.example"
	const publicHost = "smtp.public.example"

	t.Run("empty connection type defaults to the internal host", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, internalHost, "")
		rec := smtpCreateRequest(t, o, `{"name": "ci"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeCreate(t, rec)
		if res.Data.Host != internalHost {
			t.Fatalf("host = %q, want the internal hostname %q", res.Data.Host, internalHost)
		}
		if res.Data.Port != 2526 || res.Data.Encryption != "none" {
			t.Fatalf("port/encryption = (%d, %q), want (2526, \"none\")", res.Data.Port, res.Data.Encryption)
		}
		if res.Data.Username == "" || res.Data.Password == "" {
			t.Fatal("create response missing username or password")
		}
		var n int64
		if err := db.Model(&models.SMTPCredential{}).Count(&n).Error; err != nil {
			t.Fatalf("count credentials: %v", err)
		}
		if n != 1 {
			t.Fatalf("credential rows = %d, want 1", n)
		}
		var stored models.SMTPCredential
		if err := db.First(&stored).Error; err != nil {
			t.Fatalf("load credential: %v", err)
		}
		if stored.ConnectionType != smtprelay.ConnectionTypeInternal {
			t.Fatalf("persisted connection_type = %q, want %q", stored.ConnectionType, smtprelay.ConnectionTypeInternal)
		}
	})

	t.Run("public connection type advertises the public hostname", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, internalHost, publicHost)
		// Any casing is accepted: the type is normalized before use.
		rec := smtpCreateRequest(t, o, `{"name": "edge", "connection_type": "PuBlIc"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
		}
		res := smtpDecodeCreate(t, rec)
		if res.Data.Host != publicHost {
			t.Fatalf("host = %q, want the public hostname %q", res.Data.Host, publicHost)
		}
		var stored models.SMTPCredential
		if err := db.First(&stored).Error; err != nil {
			t.Fatalf("load credential: %v", err)
		}
		if stored.ConnectionType != smtprelay.ConnectionTypePublic {
			t.Fatalf("persisted connection_type = %q, want %q", stored.ConnectionType, smtprelay.ConnectionTypePublic)
		}
	})

	t.Run("public without a configured endpoint is refused", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, internalHost, "")
		rec := smtpCreateRequest(t, o, `{"name": "edge", "connection_type": "public"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("create = %d: %s, want 400", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Public SMTP endpoint is not configured on this server") {
			t.Fatalf("error body does not name the missing public endpoint: %s", rec.Body.String())
		}
		var n int64
		if err := db.Model(&models.SMTPCredential{}).Count(&n).Error; err != nil {
			t.Fatalf("count credentials: %v", err)
		}
		if n != 0 {
			t.Fatalf("refused create still wrote %d credential row(s)", n)
		}
	})

	t.Run("invalid connection type is refused", func(t *testing.T) {
		o, db := newSMTPCredentialTestServer(t, internalHost, publicHost)
		rec := smtpCreateRequest(t, o, `{"name": "edge", "connection_type": "both"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("create = %d: %s, want 400", rec.Code, rec.Body.String())
		}
		var n int64
		if err := db.Model(&models.SMTPCredential{}).Count(&n).Error; err != nil {
			t.Fatalf("count credentials: %v", err)
		}
		if n != 0 {
			t.Fatalf("refused create still wrote %d credential row(s)", n)
		}
	})
}
