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

package migration

import (
	"os"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gl "gorm.io/gorm/logger"
)

// TestMigrateSmoke runs the full schema migration against a scratch database.
// It is skipped unless MIGRATION_SMOKE_DSN is set.
func TestMigrateSmoke(t *testing.T) {
	dsn := os.Getenv("MIGRATION_SMOKE_DSN")
	if dsn == "" {
		t.Skip("set MIGRATION_SMOKE_DSN to run")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: gl.Default.LogMode(gl.Silent)})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := Run(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var idx string
	if err := db.Raw(`SELECT indexdef FROM pg_indexes WHERE indexname = 'idx_notification_open'`).
		Scan(&idx).Error; err != nil || idx == "" {
		t.Fatalf("partial unique index missing: %v (%q)", err, idx)
	}
	t.Logf("index: %s", idx)

	// The AutoMigrate fleet creates the domain FKs from the model associations
	// without ON DELETE CASCADE; runConstraints must replace the non-cascading
	// copies in place or every domain delete fails with SQLSTATE 23503
	// (domain_signing_keys rows exist for every DKIM-enabled domain).
	for _, con := range []string{
		"fk_domain_signing_keys_domain",
		"fk_dns_provider_credentials_domain",
		"fk_dns_publication_states_domain",
		"fk_inbound_emails_domain",
	} {
		var delType string
		if err := db.Raw(`SELECT confdeltype FROM pg_constraint WHERE conname = ?`, con).
			Scan(&delType).Error; err != nil {
			t.Fatalf("%s: query: %v", con, err)
		}
		if delType != "c" {
			t.Fatalf("%s: confdeltype = %q, want 'c' (ON DELETE CASCADE)", con, delType)
		}
		t.Logf("%s: cascade", con)
	}
}
