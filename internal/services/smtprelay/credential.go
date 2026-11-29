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
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/goposta/posta/internal/models"
	"github.com/goposta/posta/internal/storage/repositories"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// SMTPUsernamePrefix identifies a generated SMTP Relay username.
const SMTPUsernamePrefix = "smtp_"

// Per-credential domain scope (RF-F033): "multiple" keeps the pre-existing
// unrestricted behavior (any tenant-verified sender domain), "single" pins
// the credential to exactly one domain — enforced at SMTP time on both
// listeners (MSA + relay), fail-closed.
const (
	DomainScopeMultiple = "multiple"
	DomainScopeSingle   = "single"
)

// Per-credential connection type: which SMTP hostname the dashboard displays
// for the credential. "internal" (default) shows the server's internal relay
// hostname, "public" the public endpoint. Display metadata only — the same
// credential authenticates on either hostname, so no auth behavior depends
// on it.
const (
	ConnectionTypeInternal = "internal"
	ConnectionTypePublic   = "public"
)

// Sentinel errors the HTTP handler maps to status codes: ErrUsernameTaken →
// 409; the remaining ones → 400.
var (
	ErrUsernameTaken         = errors.New("username already taken")
	ErrCredentialRevoked     = errors.New("revoked credentials cannot be edited")
	ErrInvalidUsername       = errors.New("invalid username")
	ErrInvalidName           = errors.New("invalid name")
	ErrInvalidDomainScope    = errors.New("invalid domain_scope")
	ErrDomainRequired        = errors.New("a domain is required when domain_scope is single")
	ErrInvalidConnectionType = errors.New("invalid connection_type")
)

// usernameRegexp pins the custom-username shape: 3-64 characters of
// [a-z0-9._-], starting with a letter or digit.
var usernameRegexp = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,63}$`)

type CredentialService struct {
	repo *repositories.SMTPCredentialRepository
}

func NewCredentialService(repo *repositories.SMTPCredentialRepository) *CredentialService {
	return &CredentialService{repo: repo}
}

// normalizeUsername trims and lowercases a candidate username.
func normalizeUsername(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// validUsername reports whether s is a valid SMTP Relay username: 3-64
// characters of [a-z0-9._-] starting with a letter or digit (the generated
// "smtp_<16 hex>" usernames satisfy it by construction).
func validUsername(s string) bool {
	return usernameRegexp.MatchString(s)
}

// normalizeDomain trims and lowercases a candidate scope domain.
func normalizeDomain(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// normalizeDomainScope validates a create-time domain scope: "" defaults to
// "multiple" (unrestricted); "single" requires a non-empty normalized domain;
// "multiple" forces the domain empty (it carries no meaning there). Any other
// scope value is refused.
func normalizeDomainScope(domainScope, domain string) (string, string, error) {
	switch domainScope {
	case "", DomainScopeMultiple:
		return DomainScopeMultiple, "", nil
	case DomainScopeSingle:
		d := normalizeDomain(domain)
		if d == "" {
			return "", "", ErrDomainRequired
		}
		return DomainScopeSingle, d, nil
	default:
		return "", "", fmt.Errorf("%w: %q (use \"\", \"multiple\" or \"single\")", ErrInvalidDomainScope, domainScope)
	}
}

// normalizeConnectionType validates a create-time connection type: "" defaults
// to "internal" (today's displayed-host behavior); "internal"/"public" pass
// through after trimming and lowercasing; anything else is refused with
// ErrInvalidConnectionType.
func normalizeConnectionType(s string) (string, error) {
	switch t := strings.ToLower(strings.TrimSpace(s)); t {
	case "":
		return ConnectionTypeInternal, nil
	case ConnectionTypeInternal, ConnectionTypePublic:
		return t, nil
	default:
		return "", fmt.Errorf("%w: %q (use \"\", \"internal\" or \"public\")", ErrInvalidConnectionType, s)
	}
}

// GenerateCredential keeps the pre-scope signature: the username is generated
// ("smtp_" + 16 hex chars), the credential is unrestricted ("multiple") and
// carries the default internal connection type.
func (s *CredentialService) GenerateCredential(userID, workspaceID uint, name string, allowedIPs []string) (username, password string, cred *models.SMTPCredential, err error) {
	return s.GenerateCredentialWithOpts(userID, workspaceID, name, allowedIPs, "", "", "", "")
}

// GenerateCredentialWithOpts creates a credential with an optional custom
// username, an optional per-credential domain scope and an optional
// connection type ("" → internal). An empty username falls back to the
// generated "smtp_<16 hex>" path; a custom one is normalized, validated and
// pre-checked for uniqueness (the uniqueIndex on the column stays the last
// line of defense, mapped to ErrUsernameTaken).
func (s *CredentialService) GenerateCredentialWithOpts(userID, workspaceID uint, name string, allowedIPs []string, username, domainScope, domain, connectionType string) (string, string, *models.SMTPCredential, error) {
	scope, scopedDomain, err := normalizeDomainScope(domainScope, domain)
	if err != nil {
		return "", "", nil, err
	}
	connType, err := normalizeConnectionType(connectionType)
	if err != nil {
		return "", "", nil, err
	}

	username = normalizeUsername(username)
	if username == "" {
		userBytes := make([]byte, 8)
		if _, err = rand.Read(userBytes); err != nil {
			return "", "", nil, fmt.Errorf("failed to generate username: %w", err)
		}
		username = SMTPUsernamePrefix + hex.EncodeToString(userBytes)
	} else {
		if !validUsername(username) {
			return "", "", nil, fmt.Errorf("%w: must be 3-64 characters of [a-z0-9._-] starting with a letter or digit", ErrInvalidUsername)
		}
		if existing, lookupErr := s.repo.FindByUsername(username); lookupErr == nil && existing != nil {
			return "", "", nil, ErrUsernameTaken
		} else if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return "", "", nil, lookupErr
		}
	}

	passBytes := make([]byte, 32)
	if _, err = rand.Read(passBytes); err != nil {
		return "", "", nil, fmt.Errorf("failed to generate password: %w", err)
	}
	password := hex.EncodeToString(passBytes)

	hash, err := hashPassword(password)
	if err != nil {
		return "", "", nil, fmt.Errorf("failed to hash password: %w", err)
	}

	cred := &models.SMTPCredential{
		WorkspaceID:    workspaceID,
		UserID:         userID,
		Name:           name,
		Username:       username,
		PasswordHash:   hash,
		AllowedIPs:     allowedIPs,
		DomainScope:    scope,
		Domain:         scopedDomain,
		ConnectionType: connType,
	}

	if err = s.repo.Create(cred); err != nil {
		if isDuplicateKeyError(err) {
			return "", "", nil, ErrUsernameTaken
		}
		return "", "", nil, err
	}

	return username, password, cred, nil
}

// UpdateIdentity normalizes and validates the credential's editable identity
// (display name + username), refuses revoked credentials, enforces username
// uniqueness excluding the credential's own row, and persists the change. On
// success cred carries the updated values (the caller returns it directly).
func (s *CredentialService) UpdateIdentity(cred *models.SMTPCredential, name, username string) error {
	if cred.Revoked {
		return ErrCredentialRevoked
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalidName)
	}
	username = normalizeUsername(username)
	if !validUsername(username) {
		return fmt.Errorf("%w: must be 3-64 characters of [a-z0-9._-] starting with a letter or digit", ErrInvalidUsername)
	}
	if existing, lookupErr := s.repo.FindByUsernameExcludingID(username, cred.ID); lookupErr == nil && existing != nil {
		return ErrUsernameTaken
	} else if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
		return lookupErr
	}
	if err := s.repo.Updates(cred.ID, map[string]any{"name": name, "username": username}); err != nil {
		if isDuplicateKeyError(err) {
			return ErrUsernameTaken
		}
		return err
	}
	cred.Name = name
	cred.Username = username
	return nil
}

// isDuplicateKeyError reports whether err is a unique-constraint violation.
// gorm is opened without TranslateError (storage/postgres.go,
// storage/sqlite.go), so violations surface as raw driver errors; the message
// match covers both the PostgreSQL ("duplicate key value violates unique
// constraint") and SQLite ("UNIQUE constraint failed") wordings, and
// gorm.ErrDuplicatedKey is honoured in case error translation is enabled
// later.
func isDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "duplicate key value violates unique constraint") ||
		strings.Contains(msg, "UNIQUE constraint failed")
}

// VerifyPassword reports whether password matches cred's stored hash, and
// transparently migrates pre-R-25 rows: a successful login against a legacy
// unsalted SHA-256 digest re-hashes the credential with bcrypt (R-25). repo may
// be nil, in which case a legacy row verifies without being upgraded.
func VerifyPassword(repo *repositories.SMTPCredentialRepository, cred *models.SMTPCredential, password string) bool {
	ok, legacy := verifyPasswordHash(cred.PasswordHash, password)
	if !ok || !legacy || repo == nil {
		return ok
	}
	// Re-hash only when the row still carries the digest that was just
	// verified, so a concurrent upgrade (or revoke/reset) is never clobbered.
	hash, err := hashPassword(password)
	if err != nil {
		return true
	}
	_ = repo.UpdatePasswordHashIfUnchanged(cred.ID, cred.PasswordHash, hash)
	return true
}

// verifyPasswordHash reports whether password matches hash and whether hash is
// a legacy digest that should be upgraded. Bcrypt digests go through
// bcrypt.CompareHashAndPassword (constant-time by construction); legacy
// hex(sha256(password)) rows from before R-25 are compared with
// subtle.ConstantTimeCompare so a wrong password costs the same as a right one.
func verifyPasswordHash(hash, password string) (ok, legacy bool) {
	if isBcryptHash(hash) {
		return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil, false
	}
	expected := legacyHashPassword(password)
	return subtle.ConstantTimeCompare([]byte(hash), []byte(expected)) == 1, true
}

// hashPassword returns the bcrypt digest used for new credentials (R-25):
// salted, with a real KDF, unlike the pre-R-25 bare SHA-256.
func hashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// legacyHashPassword is the pre-R-25 storage form, kept only to verify and
// migrate existing rows. Do not use for new credentials.
func legacyHashPassword(password string) string {
	h := sha256.Sum256([]byte(password))
	return hex.EncodeToString(h[:])
}

// isBcryptHash reports whether hash looks like a bcrypt digest ($2a/$2b/$2y).
func isBcryptHash(hash string) bool {
	return len(hash) > 4 && hash[0] == '$' && strings.HasPrefix(hash, "$2")
}
