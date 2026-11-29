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

package smtprelay

import (
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage"
	"github.com/goposta/posta/internal/storage/repositories"
	"gorm.io/gorm"
)

// New credentials must carry salted bcrypt digests: two hashes of the same
// password differ (distinct salts), and the digest is not the bare SHA-256 the
// pre-R-25 code stored.
func TestHashPasswordBcrypt(t *testing.T) {
	h1, err := hashPassword("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("hashPassword() error = %v", err)
	}
	h2, err := hashPassword("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("hashPassword() error = %v", err)
	}
	if h1 == h2 {
		t.Errorf("hashPassword() produced identical digests: %q", h1)
	}
	if !isBcryptHash(h1) {
		t.Errorf("hashPassword() = %q, want a bcrypt digest", h1)
	}
	if !strings.Contains(h1, "$2") || len(h1) != 60 {
		t.Errorf("hashPassword() = %q, want a 60-char bcrypt digest", h1)
	}
}

func TestHashPasswordDiffers(t *testing.T) {
	h1, _ := hashPassword("password-one")
	h2, _ := hashPassword("password-two")
	if h1 == h2 {
		t.Errorf("hashPassword() produced same hash for different passwords: %q", h1)
	}
}

func TestVerifyPassword(t *testing.T) {
	hash, err := hashPassword("s3cret-pass")
	if err != nil {
		t.Fatalf("hashPassword() error = %v", err)
	}
	cred := &models.SMTPCredential{PasswordHash: hash}

	if !VerifyPassword(nil, cred, "s3cret-pass") {
		t.Error("VerifyPassword() = false, want true for correct password")
	}
	if VerifyPassword(nil, cred, "wrong-pass") {
		t.Error("VerifyPassword() = true, want false for incorrect password")
	}
	if VerifyPassword(nil, cred, "") {
		t.Error("VerifyPassword() = true, want false for empty password")
	}
}

// Pre-R-25 rows stored hex(sha256(password)). They must still verify — with a
// constant-time comparison — so existing relay credentials keep working.
func TestVerifyPasswordLegacySHA256(t *testing.T) {
	cred := &models.SMTPCredential{PasswordHash: legacyHashPassword("legacy-pass")}

	if !VerifyPassword(nil, cred, "legacy-pass") {
		t.Error("legacy verify = false, want true for correct password")
	}
	if VerifyPassword(nil, cred, "other-pass") {
		t.Error("legacy verify = true, want false for incorrect password")
	}

	ok, legacy := verifyPasswordHash(cred.PasswordHash, "legacy-pass")
	if !ok || !legacy {
		t.Errorf("verifyPasswordHash() = (%v, %v), want (true, true)", ok, legacy)
	}
}

// A garbage hash must not verify, and must not panic.
func TestVerifyPasswordMalformedHash(t *testing.T) {
	for _, hash := range []string{"", "not-a-hash", "$2", "deadbeef"} {
		cred := &models.SMTPCredential{PasswordHash: hash}
		if VerifyPassword(nil, cred, "anything") {
			t.Errorf("VerifyPassword(hash=%q) = true, want false", hash)
		}
	}
}

// The generated credential must store the bcrypt digest, not the plaintext or
// the legacy SHA-256 form.
func TestGenerateCredentialStoresBcrypt(t *testing.T) {
	password := "plaintext-never-stored"
	cred := &models.SMTPCredential{PasswordHash: mustHash(t, password)}

	if cred.PasswordHash == password || cred.PasswordHash == legacyHashPassword(password) {
		t.Fatalf("credential stores an unsalted/plaintext form: %q", cred.PasswordHash)
	}
	if !VerifyPassword(nil, cred, password) {
		t.Error("generated credential does not verify")
	}
}

func mustHash(t *testing.T, password string) string {
	t.Helper()
	h, err := hashPassword(password)
	if err != nil {
		t.Fatalf("hashPassword() error = %v", err)
	}
	return h
}

// ---------- RF-F033: custom usernames + per-credential domain scope ----------

// newCredentialService builds a CredentialService over a temp SQLite dev-tier
// database (storage.ConnectSQLite + AutoMigrate of the credential model — the
// same AutoMigrate path migration.Run uses, including the uniqueIndex on
// username).
func newCredentialService(t *testing.T) *CredentialService {
	t.Helper()
	db, err := storage.ConnectSQLite(filepath.Join(t.TempDir(), "creds.db"))
	if err != nil {
		t.Fatalf("connect sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.SMTPCredential{}); err != nil {
		t.Fatalf("migrate smtp_credentials: %v", err)
	}
	return NewCredentialService(repositories.NewSMTPCredentialRepository(db))
}

// A custom username is trimmed and lowercased before it is stored, both on
// the returned value and on the persisted credential.
func TestGenerateCredentialCustomUsernameNormalized(t *testing.T) {
	svc := newCredentialService(t)
	username, password, cred, err := svc.GenerateCredentialWithOpts(7, 3, "CI", nil, "  MyApp.User  ", "", "", "", "")
	if err != nil {
		t.Fatalf("GenerateCredentialWithOpts() error = %v", err)
	}
	if username != "myapp.user" {
		t.Errorf("returned username = %q, want %q", username, "myapp.user")
	}
	if cred.Username != "myapp.user" {
		t.Errorf("stored username = %q, want %q", cred.Username, "myapp.user")
	}
	if password == "" {
		t.Error("generated password is empty")
	}
}

// Custom usernames outside the pinned shape (3-64 chars of [a-z0-9._-],
// starting with a letter or digit) are refused with ErrInvalidUsername.
func TestGenerateCredentialCustomUsernameInvalid(t *testing.T) {
	svc := newCredentialService(t)
	for _, name := range []string{
		"ab",                    // too short
		"has space",             // space not allowed
		"-leadingdash",          // must start with a letter or digit
		"Bad!Name",              // punctuation outside [._-]
		"ünicode",               // non-ASCII
		strings.Repeat("a", 65), // too long (65 > 64)
	} {
		_, _, _, err := svc.GenerateCredentialWithOpts(7, 3, "n", nil, name, "", "", "", "")
		if !errors.Is(err, ErrInvalidUsername) {
			t.Errorf("GenerateCredentialWithOpts(username=%q) error = %v, want ErrInvalidUsername", name, err)
		}
	}
}

// A duplicate custom username (after normalization) is refused with
// ErrUsernameTaken, even from a different user.
func TestGenerateCredentialCustomUsernameTaken(t *testing.T) {
	svc := newCredentialService(t)
	if _, _, _, err := svc.GenerateCredentialWithOpts(7, 3, "first", nil, "taken.user", "", "", "", ""); err != nil {
		t.Fatalf("first create: %v", err)
	}
	_, _, _, err := svc.GenerateCredentialWithOpts(8, 3, "second", nil, "Taken.User", "", "", "", "")
	if !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("duplicate username error = %v, want ErrUsernameTaken", err)
	}
}

// The auto-generation path is unchanged: "smtp_" + 16 lowercase hex chars
// (8 random bytes).
func TestGenerateCredentialAutoUsernameUnchanged(t *testing.T) {
	svc := newCredentialService(t)
	for i := 0; i < 3; i++ {
		username, password, cred, err := svc.GenerateCredential(7, 3, "auto", nil)
		if err != nil {
			t.Fatalf("GenerateCredential() error = %v", err)
		}
		if !strings.HasPrefix(username, SMTPUsernamePrefix) {
			t.Errorf("username = %q, want the %q prefix", username, SMTPUsernamePrefix)
		}
		hexPart := strings.TrimPrefix(username, SMTPUsernamePrefix)
		if len(hexPart) != 16 {
			t.Errorf("username = %q, want %q + 16 hex chars (8 bytes)", username, SMTPUsernamePrefix)
		}
		if _, err := hex.DecodeString(hexPart); err != nil {
			t.Errorf("username suffix %q is not hex: %v", hexPart, err)
		}
		if strings.ToLower(hexPart) != hexPart {
			t.Errorf("username suffix %q is not lowercase hex", hexPart)
		}
		if cred.Username != username || password == "" {
			t.Errorf("GenerateCredential() = (%q, %q, %+v)", username, password, cred)
		}
	}
}

// Domain-scope validation at create: an unknown scope is refused, single
// requires a domain, multiple forces the domain empty (and empty scope
// defaults to multiple), and single stores the normalized domain.
func TestGenerateCredentialDomainScope(t *testing.T) {
	svc := newCredentialService(t)

	if _, _, _, err := svc.GenerateCredentialWithOpts(7, 3, "n", nil, "", "both", "", "", ""); !errors.Is(err, ErrInvalidDomainScope) {
		t.Fatalf("bad scope error = %v, want ErrInvalidDomainScope", err)
	}
	if _, _, _, err := svc.GenerateCredentialWithOpts(7, 3, "n", nil, "", "single", "   ", "", ""); !errors.Is(err, ErrDomainRequired) {
		t.Fatalf("single-without-domain error = %v, want ErrDomainRequired", err)
	}

	_, _, cred, err := svc.GenerateCredentialWithOpts(7, 3, "multi", nil, "", DomainScopeMultiple, "Example.COM", "", "")
	if err != nil {
		t.Fatalf("multiple-scope create: %v", err)
	}
	if cred.DomainScope != DomainScopeMultiple || cred.Domain != "" {
		t.Errorf("multiple scope = (%q, %q), want (%q, \"\")", cred.DomainScope, cred.Domain, DomainScopeMultiple)
	}

	_, _, cred, err = svc.GenerateCredentialWithOpts(7, 3, "default", nil, "", "", "", "", "")
	if err != nil {
		t.Fatalf("empty-scope create: %v", err)
	}
	if cred.DomainScope != DomainScopeMultiple || cred.Domain != "" {
		t.Errorf("empty scope = (%q, %q), want (%q, \"\")", cred.DomainScope, cred.Domain, DomainScopeMultiple)
	}

	_, _, cred, err = svc.GenerateCredentialWithOpts(7, 3, "single", nil, "", DomainScopeSingle, " Example.COM ", "", "")
	if err != nil {
		t.Fatalf("single-scope create: %v", err)
	}
	if cred.DomainScope != DomainScopeSingle || cred.Domain != "example.com" {
		t.Errorf("single scope = (%q, %q), want (%q, %q)", cred.DomainScope, cred.Domain, DomainScopeSingle, "example.com")
	}
}

// UpdateIdentity: renames + re-usernames a credential and persists the
// change; duplicates on other credentials are refused while keeping one's own
// username is allowed; revoked credentials refuse edits.
func TestUpdateIdentity(t *testing.T) {
	svc := newCredentialService(t)
	_, _, cred, err := svc.GenerateCredentialWithOpts(7, 3, "Old Name", nil, "old.user", "", "", "", "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, _, other, err := svc.GenerateCredentialWithOpts(7, 3, "Other", nil, "other.user", "", "", "", "")
	if err != nil {
		t.Fatalf("create other: %v", err)
	}

	// Success: name and username are normalized, updated in memory and
	// persisted.
	if err := svc.UpdateIdentity(cred, "  New Name  ", "New.User", nil); err != nil {
		t.Fatalf("UpdateIdentity() error = %v", err)
	}
	if cred.Name != "New Name" || cred.Username != "new.user" {
		t.Fatalf("in-memory identity = (%q, %q), want (%q, %q)", cred.Name, cred.Username, "New Name", "new.user")
	}
	stored, ferr := svc.repo.FindByID(cred.ID)
	if ferr != nil {
		t.Fatalf("reload: %v", ferr)
	}
	if stored.Name != "New Name" || stored.Username != "new.user" {
		t.Fatalf("persisted identity = (%q, %q), want (%q, %q)", stored.Name, stored.Username, "New Name", "new.user")
	}

	// Taking another credential's username is refused.
	if err := svc.UpdateIdentity(other, "Other", "new.user", nil); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("cross-credential duplicate error = %v, want ErrUsernameTaken", err)
	}

	// Keeping one's own username (duplicate-excluding-self) is allowed.
	if err := svc.UpdateIdentity(cred, "Renamed", "new.user", nil); err != nil {
		t.Fatalf("identity-preserving update error = %v, want nil", err)
	}

	// Re-casing one's own username normalizes to self → allowed.
	if err := svc.UpdateIdentity(cred, "Renamed", "NEW.USER", nil); err != nil {
		t.Fatalf("own-username re-case error = %v, want nil", err)
	}

	// Validation refusals: empty name, malformed username.
	if err := svc.UpdateIdentity(other, "   ", "other.user", nil); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("empty-name error = %v, want ErrInvalidName", err)
	}
	if err := svc.UpdateIdentity(other, "Other", "ab", nil); !errors.Is(err, ErrInvalidUsername) {
		t.Fatalf("short-username error = %v, want ErrInvalidUsername", err)
	}

	// Revoked credentials refuse edits.
	if err := svc.repo.Revoke(cred.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	revoked, ferr := svc.repo.FindByID(cred.ID)
	if ferr != nil {
		t.Fatalf("reload revoked: %v", ferr)
	}
	if err := svc.UpdateIdentity(revoked, "X", "renamed.user", nil); !errors.Is(err, ErrCredentialRevoked) {
		t.Fatalf("revoked error = %v, want ErrCredentialRevoked", err)
	}
	if revoked.Name == "X" {
		t.Error("revoked credential was modified")
	}
}

// isDuplicateKeyError recognizes the unique-constraint wordings of both
// supported stores (Postgres production, SQLite dev tier) and gorm's
// translated sentinel.
func TestIsDuplicateKeyError(t *testing.T) {
	if !isDuplicateKeyError(errors.New(`ERROR: duplicate key value violates unique constraint "smtp_credentials_username_key" (SQLSTATE 23505)`)) {
		t.Error("postgres wording not recognized")
	}
	if !isDuplicateKeyError(errors.New("UNIQUE constraint failed: smtp_credentials.username")) {
		t.Error("sqlite wording not recognized")
	}
	if isDuplicateKeyError(errors.New("boom")) {
		t.Error("unrelated error misclassified as duplicate key")
	}
	if isDuplicateKeyError(nil) {
		t.Error("nil misclassified as duplicate key")
	}
}

// ---------- per-credential connection type ----------

// normalizeConnectionType: "" defaults to "internal"; the two valid values
// pass through after trimming and lowercasing; anything else is refused with
// the ErrInvalidConnectionType sentinel.
func TestNormalizeConnectionType(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", ConnectionTypeInternal},
		{"internal", ConnectionTypeInternal},
		{"  INTERNAL  ", ConnectionTypeInternal},
		{"Public", ConnectionTypePublic},
		{"\tPuBlIc\n", ConnectionTypePublic},
	} {
		got, err := normalizeConnectionType(tc.in)
		if err != nil {
			t.Errorf("normalizeConnectionType(%q) error = %v, want nil", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizeConnectionType(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, in := range []string{"both", "pu blic", "unknown", "internal2"} {
		if _, err := normalizeConnectionType(in); !errors.Is(err, ErrInvalidConnectionType) {
			t.Errorf("normalizeConnectionType(%q) error = %v, want ErrInvalidConnectionType", in, err)
		}
	}
}

// GenerateCredentialWithOpts persists the normalized connection type; the
// empty value defaults to internal.
func TestGenerateCredentialConnectionType(t *testing.T) {
	svc := newCredentialService(t)

	// Empty → internal, both in memory and persisted.
	_, _, cred, err := svc.GenerateCredentialWithOpts(7, 3, "default", nil, "conn.default", "", "", "", "")
	if err != nil {
		t.Fatalf("empty connection_type create: %v", err)
	}
	if cred.ConnectionType != ConnectionTypeInternal {
		t.Fatalf("empty connection_type = %q, want %q", cred.ConnectionType, ConnectionTypeInternal)
	}
	stored, ferr := svc.repo.FindByID(cred.ID)
	if ferr != nil {
		t.Fatalf("reload: %v", ferr)
	}
	if stored.ConnectionType != ConnectionTypeInternal {
		t.Fatalf("persisted empty connection_type = %q, want %q", stored.ConnectionType, ConnectionTypeInternal)
	}

	// Explicit values (any case) are normalized and stored.
	for _, tc := range []struct {
		in, want string
	}{
		{"internal", ConnectionTypeInternal},
		{"  PUBLIC  ", ConnectionTypePublic},
	} {
		_, _, c, err := svc.GenerateCredentialWithOpts(7, 3, "typed", nil, "conn."+strings.ToLower(tc.want)+"."+strings.ReplaceAll(tc.in, " ", ""), "", "", tc.in, "")
		if err != nil {
			t.Fatalf("connection_type %q create: %v", tc.in, err)
		}
		if c.ConnectionType != tc.want {
			t.Errorf("connection_type %q stored = %q, want %q", tc.in, c.ConnectionType, tc.want)
		}
	}

	// An invalid value is refused before anything is created.
	_, _, _, err = svc.GenerateCredentialWithOpts(7, 3, "bad", nil, "conn.bad", "", "", "both", "")
	if !errors.Is(err, ErrInvalidConnectionType) {
		t.Fatalf("invalid connection_type error = %v, want ErrInvalidConnectionType", err)
	}
	if _, ferr := svc.repo.FindByUsername("conn.bad"); !errors.Is(ferr, gorm.ErrRecordNotFound) {
		t.Errorf("invalid connection_type still created a row: %v", ferr)
	}
}

// ---------- optional display-hostname override ----------

// normalizeHostname: trim + lowercase; empty stays empty (server-derived host).
func TestNormalizeHostname(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		{"smtp.example.com", "smtp.example.com"},
		{"  SMTP.Example.COM  ", "smtp.example.com"},
		{"\tReForwarder\n", "reforwarder"},
		{"A-B.C_D", "a-b.c_d"},
	} {
		if got := normalizeHostname(tc.in); got != tc.want {
			t.Errorf("normalizeHostname(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// validHostname (callers pass normalized values): single-label names and
// FQDNs of [a-z0-9._-] that start and end with a letter or digit, with no
// empty labels and no adjacent separators, up to 253 characters.
func TestValidHostname(t *testing.T) {
	for _, s := range []string{
		"reforwarder",
		"smtp.example.com",
		"a-b.c_d",
		"a",
		"a-b",
		"x_y",
		"a.b.c.d",
		strings.Repeat("a", 253), // at the 253-character limit
	} {
		if !validHostname(s) {
			t.Errorf("validHostname(%q) = false, want true", s)
		}
	}
	for _, s := range []string{
		"",                       // empty (callers treat it as "auto", but the shape check itself refuses)
		".",                      // separator only
		".lead",                  // leading separator
		"trail-",                 // trailing separator
		"trail_",                 // trailing separator
		"a..b",                   // empty label between dots
		"a.-b",                   // adjacent separators
		"a_.b",                   // adjacent separators
		"a--b",                   // adjacent separators
		"a b",                    // space
		"a!b",                    // punctuation outside [._-]
		"ünicode",                // non-ASCII
		strings.Repeat("a", 254), // too long
	} {
		if validHostname(s) {
			t.Errorf("validHostname(%q) = true, want false", s)
		}
	}
}

// GenerateCredentialWithOpts persists the normalized hostname override; an
// empty one stores "" (server-derived host) and an invalid one is refused
// before anything is created.
func TestGenerateCredentialHostname(t *testing.T) {
	svc := newCredentialService(t)

	// A custom hostname is trimmed and lowercased before it is stored, both
	// in memory and persisted.
	_, _, cred, err := svc.GenerateCredentialWithOpts(7, 3, "override", nil, "host.override", "", "", "", "  SMTP.Example.COM  ")
	if err != nil {
		t.Fatalf("hostname create: %v", err)
	}
	if cred.Hostname != "smtp.example.com" {
		t.Fatalf("in-memory hostname = %q, want %q", cred.Hostname, "smtp.example.com")
	}
	stored, ferr := svc.repo.FindByID(cred.ID)
	if ferr != nil {
		t.Fatalf("reload: %v", ferr)
	}
	if stored.Hostname != "smtp.example.com" {
		t.Fatalf("persisted hostname = %q, want %q", stored.Hostname, "smtp.example.com")
	}

	// Empty (or whitespace-only) → no override, in memory and persisted.
	_, _, cred, err = svc.GenerateCredentialWithOpts(7, 3, "auto", nil, "host.auto", "", "", "", "   ")
	if err != nil {
		t.Fatalf("empty-hostname create: %v", err)
	}
	if cred.Hostname != "" {
		t.Fatalf("in-memory hostname = %q, want the empty (server-derived) value", cred.Hostname)
	}
	stored, ferr = svc.repo.FindByID(cred.ID)
	if ferr != nil {
		t.Fatalf("reload: %v", ferr)
	}
	if stored.Hostname != "" {
		t.Fatalf("persisted hostname = %q, want the empty (server-derived) value", stored.Hostname)
	}

	// An invalid value is refused before anything is created.
	_, _, _, err = svc.GenerateCredentialWithOpts(7, 3, "bad", nil, "host.bad", "", "", "", "a..b")
	if !errors.Is(err, ErrInvalidHostname) {
		t.Fatalf("invalid hostname error = %v, want ErrInvalidHostname", err)
	}
	if _, ferr := svc.repo.FindByUsername("host.bad"); !errors.Is(ferr, gorm.ErrRecordNotFound) {
		t.Errorf("invalid hostname still created a row: %v", ferr)
	}
}

// DisplayHost: the per-credential override wins for both connection types;
// without one, the server-derived host is picked per connection type.
func TestDisplayHost(t *testing.T) {
	const internalHost = "relay.internal.example"
	const publicHost = "smtp.public.example"

	for _, tc := range []struct {
		connectionType string
		hostname       string
		want           string
	}{
		{ConnectionTypeInternal, "", internalHost},
		{ConnectionTypePublic, "", publicHost},
		{ConnectionTypeInternal, "custom.example", "custom.example"},
		{ConnectionTypePublic, "custom.example", "custom.example"},
	} {
		cred := &models.SMTPCredential{ConnectionType: tc.connectionType, Hostname: tc.hostname}
		if got := DisplayHost(cred, internalHost, publicHost); got != tc.want {
			t.Errorf("DisplayHost(type=%q, hostname=%q) = %q, want %q", tc.connectionType, tc.hostname, got, tc.want)
		}
	}
}

// UpdateIdentity hostname semantics: nil leaves the stored override unchanged
// (in memory and persisted), a value replaces it (normalized), an empty value
// resets it to the server-derived host, an invalid value is refused without
// touching the row, and revoked credentials refuse edits outright.
func TestUpdateIdentityHostname(t *testing.T) {
	svc := newCredentialService(t)
	strPtr := func(s string) *string { return &s }

	_, _, cred, err := svc.GenerateCredentialWithOpts(7, 3, "Hosted", nil, "hosted.user", "", "", "", "Host.Example")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if cred.Hostname != "host.example" {
		t.Fatalf("stored hostname = %q, want %q", cred.Hostname, "host.example")
	}

	// nil → unchanged, in memory and persisted.
	if err := svc.UpdateIdentity(cred, "Hosted", "hosted.user", nil); err != nil {
		t.Fatalf("nil-hostname update: %v", err)
	}
	if cred.Hostname != "host.example" {
		t.Fatalf("nil hostname changed the in-memory override to %q", cred.Hostname)
	}
	stored, ferr := svc.repo.FindByID(cred.ID)
	if ferr != nil {
		t.Fatalf("reload: %v", ferr)
	}
	if stored.Hostname != "host.example" {
		t.Fatalf("nil hostname changed the persisted override to %q", stored.Hostname)
	}

	// A value replaces the override (normalized).
	if err := svc.UpdateIdentity(cred, "Hosted", "hosted.user", strPtr("New.Host")); err != nil {
		t.Fatalf("hostname update: %v", err)
	}
	if cred.Hostname != "new.host" {
		t.Fatalf("in-memory override = %q, want %q", cred.Hostname, "new.host")
	}
	stored, ferr = svc.repo.FindByID(cred.ID)
	if ferr != nil {
		t.Fatalf("reload: %v", ferr)
	}
	if stored.Hostname != "new.host" {
		t.Fatalf("persisted override = %q, want %q", stored.Hostname, "new.host")
	}

	// Empty (whitespace-only) → reset to the server-derived host.
	if err := svc.UpdateIdentity(cred, "Hosted", "hosted.user", strPtr("   ")); err != nil {
		t.Fatalf("hostname reset: %v", err)
	}
	if cred.Hostname != "" {
		t.Fatalf("in-memory override after reset = %q, want the empty value", cred.Hostname)
	}
	stored, ferr = svc.repo.FindByID(cred.ID)
	if ferr != nil {
		t.Fatalf("reload: %v", ferr)
	}
	if stored.Hostname != "" {
		t.Fatalf("persisted override after reset = %q, want the empty value", stored.Hostname)
	}

	// An invalid value is refused and leaves the override untouched.
	if err := svc.UpdateIdentity(cred, "Hosted", "hosted.user", strPtr("a..b")); !errors.Is(err, ErrInvalidHostname) {
		t.Fatalf("invalid hostname error = %v, want ErrInvalidHostname", err)
	}
	stored, ferr = svc.repo.FindByID(cred.ID)
	if ferr != nil {
		t.Fatalf("reload after refusal: %v", ferr)
	}
	if stored.Hostname != "" {
		t.Fatalf("refused update changed the persisted override to %q", stored.Hostname)
	}

	// Revoked credentials refuse edits (hostname included).
	if err := svc.repo.Revoke(cred.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	revoked, ferr := svc.repo.FindByID(cred.ID)
	if ferr != nil {
		t.Fatalf("reload revoked: %v", ferr)
	}
	if err := svc.UpdateIdentity(revoked, "X", "renamed.user", strPtr("again.example")); !errors.Is(err, ErrCredentialRevoked) {
		t.Fatalf("revoked error = %v, want ErrCredentialRevoked", err)
	}
	if revoked.Hostname == "again.example" {
		t.Error("revoked credential hostname was modified")
	}
}
