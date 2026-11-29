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
	"errors"
	"fmt"
	"strings"

	"github.com/goposta/posta/internal/config"
	"github.com/goposta/posta/internal/services/audit"
	"github.com/goposta/posta/internal/services/smtprelay"
	"github.com/goposta/posta/internal/storage/repositories"
	"github.com/jkaninda/okapi"
)

type SMTPCredentialHandler struct {
	service    *smtprelay.CredentialService
	repo       *repositories.SMTPCredentialRepository
	domainRepo *repositories.DomainRepository
	cfg        *config.Config
	audit      *audit.Logger
}

func NewSMTPCredentialHandler(service *smtprelay.CredentialService, repo *repositories.SMTPCredentialRepository, cfg *config.Config, audit *audit.Logger) *SMTPCredentialHandler {
	return &SMTPCredentialHandler{
		service: service,
		repo:    repo,
		cfg:     cfg,
		audit:   audit,
	}
}

// SetDomainRepo attaches the domain repository used to validate the single-
// domain scope at create time (setter injection: the SMTP-relay handler block
// in routes.go sits in a different scope than the domain repo, so the route
// layer calls h.smtpCredential.SetDomainRepo(domainRepo) after construction).
// A nil repository disables single-scope credentials (400 at create).
func (h *SMTPCredentialHandler) SetDomainRepo(repo *repositories.DomainRepository) {
	h.domainRepo = repo
}

type CreateSMTPCredentialRequest struct {
	Body struct {
		Name           string   `json:"name" required:"true"`
		AllowedIPs     []string `json:"allowed_ips"`
		Username       string   `json:"username"`
		DomainScope    string   `json:"domain_scope"`
		Domain         string   `json:"domain"`
		ConnectionType string   `json:"connection_type"`
	} `json:"body"`
}

type GetSMTPCredentialRequest struct {
	ID int `param:"id" doc:"SMTP credential ID"`
}

type UpdateSMTPCredentialRequest struct {
	ID   int `param:"id" doc:"SMTP credential ID"`
	Body struct {
		Name     string `json:"name" required:"true"`
		Username string `json:"username" required:"true"`
	} `json:"body"`
}

type RevokeSMTPCredentialRequest struct {
	ID int `param:"id"`
}

type DeleteSMTPCredentialRequest struct {
	ID int `param:"id"`
}

func (h *SMTPCredentialHandler) Create(c *okapi.Context, req *CreateSMTPCredentialRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	scope := getScope(c)
	if scope.WorkspaceID == nil {
		return c.AbortBadRequest("a workspace is required to create SMTP credentials")
	}

	// Connection type: display metadata picking which SMTP hostname the
	// dashboard shows. Fixed at creation; the same credential authenticates on
	// either hostname. Normalized here exactly like domain_scope above; the
	// service re-validates (ErrInvalidConnectionType → 400). A public type is
	// refused when the server has no public endpoint configured — never
	// advertise an unconfigured hostname.
	connectionType := strings.ToLower(strings.TrimSpace(req.Body.ConnectionType))
	switch connectionType {
	case "":
		connectionType = smtprelay.ConnectionTypeInternal
	case smtprelay.ConnectionTypeInternal, smtprelay.ConnectionTypePublic:
		// pass through
	default:
		return c.AbortBadRequest(`connection_type must be "", "internal" or "public"`)
	}
	host := h.cfg.SMTPRelayHostname
	if connectionType == smtprelay.ConnectionTypePublic {
		if strings.TrimSpace(h.cfg.SMTPRelayPublicHostname) == "" {
			return c.AbortBadRequest("Public SMTP endpoint is not configured on this server")
		}
		host = h.cfg.SMTPRelayPublicHostname
	}

	domainScope := req.Body.DomainScope
	domain := ""
	switch domainScope {
	case "":
		domainScope = smtprelay.DomainScopeMultiple
	case smtprelay.DomainScopeMultiple:
		// The domain carries no meaning for a multiple-scope credential.
		domain = ""
	case smtprelay.DomainScopeSingle:
		domain = strings.ToLower(strings.TrimSpace(req.Body.Domain))
		if domain == "" {
			return c.AbortBadRequest("a domain is required when domain_scope is single")
		}
		if h.domainRepo == nil {
			return c.AbortInternalServerError("domain scope validation is unavailable")
		}
		if !h.domainRepo.IsOwnershipVerifiedInWorkspace(*scope.WorkspaceID, domain) {
			return c.AbortBadRequest(fmt.Sprintf("domain %s is not an ownership-verified domain of this workspace", domain))
		}
	default:
		return c.AbortBadRequest(`domain_scope must be "", "multiple" or "single"`)
	}

	username, password, cred, err := h.service.GenerateCredentialWithOpts(
		scope.UserID, *scope.WorkspaceID, req.Body.Name, req.Body.AllowedIPs,
		req.Body.Username, domainScope, domain, connectionType)
	if err != nil {
		switch {
		case errors.Is(err, smtprelay.ErrUsernameTaken):
			return c.AbortConflict("an SMTP credential with this username already exists", err)
		case errors.Is(err, smtprelay.ErrInvalidUsername):
			return c.AbortBadRequest("invalid username: must be 3-64 characters of [a-z0-9._-] starting with a letter or digit", err)
		case errors.Is(err, smtprelay.ErrInvalidName):
			return c.AbortBadRequest(err.Error(), err)
		case errors.Is(err, smtprelay.ErrInvalidDomainScope), errors.Is(err, smtprelay.ErrDomainRequired), errors.Is(err, smtprelay.ErrInvalidConnectionType):
			return c.AbortBadRequest(err.Error(), err)
		default:
			return c.AbortInternalServerError("failed to create SMTP credential", err)
		}
	}

	auditMessage := "SMTP relay credential created: " + cred.Name
	if connectionType == smtprelay.ConnectionTypePublic {
		auditMessage += " (public)"
	}
	h.audit.LogCtx(c, "smtprelay.created", auditMessage, nil)

	return created(c, okapi.M{
		"id":         cred.ID,
		"name":       cred.Name,
		"username":   username,
		"password":   password,
		"host":       host,
		"port":       h.cfg.SMTPRelayPort,
		"encryption": h.cfg.SMTPRelayTLSMode,
		"created_at": cred.CreatedAt,
		"message":    "Save this password securely. It will not be shown again.",
	})
}

func (h *SMTPCredentialHandler) List(c *okapi.Context, req *ListRequest) error {
	page, size, offset := normalizePageParams(req.Page, req.Size)

	scope := getScope(c)
	if scope.WorkspaceID == nil {
		return c.AbortBadRequest("a workspace is required to list SMTP credentials")
	}

	creds, total, err := h.repo.FindByWorkspaceID(*scope.WorkspaceID, size, offset)
	if err != nil {
		return c.AbortInternalServerError("failed to list SMTP credentials")
	}

	return paginated(c, creds, total, page, size)
}

func (h *SMTPCredentialHandler) Get(c *okapi.Context, req *GetSMTPCredentialRequest) error {
	cred, err := h.repo.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, cred.UserID, &cred.WorkspaceID) {
		return c.AbortNotFound("SMTP credential not found")
	}
	return ok(c, cred)
}

// Update renames a credential and/or changes its username (RF-F033). Editing
// a revoked credential is refused with a 400; a taken username is a 409.
func (h *SMTPCredentialHandler) Update(c *okapi.Context, req *UpdateSMTPCredentialRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	cred, err := h.repo.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, cred.UserID, &cred.WorkspaceID) {
		return c.AbortNotFound("SMTP credential not found")
	}

	if err := h.service.UpdateIdentity(cred, req.Body.Name, req.Body.Username); err != nil {
		switch {
		case errors.Is(err, smtprelay.ErrUsernameTaken):
			return c.AbortConflict("an SMTP credential with this username already exists", err)
		case errors.Is(err, smtprelay.ErrCredentialRevoked):
			return c.AbortBadRequest("revoked SMTP credentials cannot be edited", err)
		case errors.Is(err, smtprelay.ErrInvalidName), errors.Is(err, smtprelay.ErrInvalidUsername):
			return c.AbortBadRequest(err.Error(), err)
		default:
			return c.AbortInternalServerError("failed to update SMTP credential", err)
		}
	}

	h.audit.LogCtx(c, "smtprelay.updated", "SMTP relay credential updated: "+cred.Name, nil)

	return ok(c, cred)
}

func (h *SMTPCredentialHandler) Revoke(c *okapi.Context, req *RevokeSMTPCredentialRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	cred, err := h.repo.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, cred.UserID, &cred.WorkspaceID) {
		return c.AbortNotFound("SMTP credential not found")
	}

	if err := h.repo.Revoke(cred.ID); err != nil {
		return c.AbortInternalServerError("failed to revoke SMTP credential")
	}

	h.audit.LogCtx(c, "smtprelay.revoked", "SMTP relay credential revoked: "+cred.Name, nil)

	return ok(c, okapi.M{"message": "SMTP credential revoked"})
}

func (h *SMTPCredentialHandler) Delete(c *okapi.Context, req *DeleteSMTPCredentialRequest) error {
	if err := requireEdit(c); err != nil {
		return c.AbortForbidden("Insufficient workspace permissions", err)
	}
	cred, err := h.repo.FindByID(uint(req.ID))
	if err != nil || !ownsResource(c, cred.UserID, &cred.WorkspaceID) {
		return c.AbortNotFound("SMTP credential not found")
	}

	if err := h.repo.Delete(cred.ID); err != nil {
		return c.AbortInternalServerError("failed to delete SMTP credential")
	}

	h.audit.LogCtx(c, "smtprelay.deleted", "SMTP relay credential deleted: "+cred.Name, nil)

	return ok(c, okapi.M{"message": "SMTP credential deleted"})
}
