//go:build integration

package handlers

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// TestDMMarketplaceContactAuthorizesKeyBundleIntegration pins the production
// authorization query used by the real DM handler. A contact grant must work
// without mutual follows, in both directions, and revocation must deny it.
// DATABASE_URL must point at a fully migrated disposable database.
func TestDMMarketplaceContactAuthorizesKeyBundleIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is required for DM marketplace integration test")
	}
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	if err := sqlDB.Ping(); err != nil {
		t.Fatalf("ping database: %v", err)
	}
	queries := db.New(sqlDB)
	ctx := context.Background()
	buyer := newIntegrationUser(t, sqlDB, queries, "buyer")
	seller := newIntegrationUser(t, sqlDB, queries, "seller")
	buyerDevice := uuid.New()
	sellerDevice := uuid.New()
	listingID := uuid.New()
	t.Cleanup(func() {
		if _, err := sqlDB.ExecContext(ctx, `DELETE FROM users WHERE id IN ($1,$2)`, buyer.ID, seller.ID); err != nil {
			t.Errorf("cleanup integration users: %v", err)
		}
	})
	curve := base64.StdEncoding.EncodeToString(make([]byte, 32))
	ed := base64.StdEncoding.EncodeToString(append([]byte{1}, make([]byte, 31)...))
	for userID, deviceID := range map[uuid.UUID]uuid.UUID{buyer.ID: buyerDevice, seller.ID: sellerDevice} {
		if _, err := sqlDB.ExecContext(ctx, `
			INSERT INTO dm_devices (device_id, user_id, identity_curve25519, identity_ed25519)
			VALUES ($1,$2,$3,$4)`, deviceID, userID, curve, ed); err != nil {
			t.Fatalf("seed DM device: %v", err)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO marketplace_listings
			(id, seller_user_id, category_slug, title, description, price_idr, city, item_condition, status, expires_at)
		VALUES ($1,$2,'electronics','Integration listing','C1 test',10000,'Jakarta','good','active',NOW()+INTERVAL '30 days')`,
		listingID, seller.ID); err != nil {
		t.Fatalf("seed listing: %v", err)
	}
	h, err := NewDMHandler(queries, sqlDB, 168*time.Hour)
	if err != nil {
		t.Fatalf("NewDMHandler: %v", err)
	}
	request := func(user db.User, target uuid.UUID, device uuid.UUID) *httptest.ResponseRecorder {
		e := newDMTestEcho(user, http.MethodGet, "/api/dm/users/:id/key-bundle", h.GetKeyBundle)
		targetPath := fmt.Sprintf("/api/dm/users/%s/key-bundle?device_id=%s&include_one_time_key=false", target, device)
		return doJSON(e, http.MethodGet, targetPath, "")
	}

	// No follow and no grant: the endpoint must remain anti-enumeration 404.
	if rec := request(buyer, seller.ID, buyerDevice); rec.Code != http.StatusNotFound {
		t.Fatalf("without grant status = %d body=%s, want 404", rec.Code, rec.Body.String())
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO marketplace_contacts (listing_id,buyer_user_id,seller_user_id,expires_at)
		VALUES ($1,$2,$3,NOW()+INTERVAL '30 days')`, listingID, buyer.ID, seller.ID); err != nil {
		t.Fatalf("seed contact grant: %v", err)
	}
	if rec := request(buyer, seller.ID, buyerDevice); rec.Code != http.StatusOK {
		t.Fatalf("buyer with grant status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if rec := request(seller, buyer.ID, sellerDevice); rec.Code != http.StatusOK {
		t.Fatalf("seller reverse grant status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if _, err := sqlDB.ExecContext(ctx, `
		UPDATE marketplace_contacts SET revoked_at=NOW() WHERE listing_id=$1 AND buyer_user_id=$2`,
		listingID, buyer.ID); err != nil {
		t.Fatalf("revoke contact grant: %v", err)
	}
	if rec := request(buyer, seller.ID, buyerDevice); rec.Code != http.StatusNotFound {
		t.Fatalf("revoked grant status = %d body=%s, want 404", rec.Code, rec.Body.String())
	}
}

func newIntegrationUser(t *testing.T, _ *sql.DB, q *db.Queries, role string) db.User {
	t.Helper()
	suffix := uuid.NewString()[:13]
	u, err := q.CreateUser(context.Background(), db.CreateUserParams{
		ZitadelID: "c1-" + suffix,
		Username:  "c1_" + role + "_" + suffix,
	})
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", role, err)
	}
	return u
}
