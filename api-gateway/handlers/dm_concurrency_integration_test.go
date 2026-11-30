//go:build integration

package handlers

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

func TestDMSimultaneousBidirectionalSendIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is required for DM concurrency integration test")
	}
	d, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Ping(); err != nil {
		t.Fatal(err)
	}
	q := db.New(d)
	ctx := context.Background()
	h, err := NewDMHandler(q, d, 168*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	a := newIntegrationUser(t, d, q, "deadlock-a")
	b := newIntegrationUser(t, d, q, "deadlock-b")
	t.Cleanup(func() {
		_, _ = d.ExecContext(context.Background(), `DELETE FROM dm_inbox WHERE sender_user_id IN ($1,$2) OR recipient_user_id IN ($1,$2)`, a.ID, b.ID)
		_, _ = d.ExecContext(context.Background(), `DELETE FROM users WHERE id IN ($1,$2)`, a.ID, b.ID)
	})
	aDevice, bDevice := uuid.New(), uuid.New()
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for userID, deviceID := range map[uuid.UUID]uuid.UUID{a.ID: aDevice, b.ID: bDevice} {
		if _, err := d.ExecContext(ctx, `INSERT INTO dm_devices (device_id,user_id,identity_curve25519,identity_ed25519) VALUES ($1,$2,$3,$3)`, deviceID, userID, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO follows (follower_id,followee_id) VALUES ($1,$2),($2,$1)`, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	echoA := newDMTestEcho(a, http.MethodPost, "/api/dm/messages", h.SendMessage)
	echoB := newDMTestEcho(b, http.MethodPost, "/api/dm/messages", h.SendMessage)

	const pairs = 24
	var wg sync.WaitGroup
	start := make(chan struct{})
	failures := make(chan string, pairs*2)
	for i := 0; i < pairs; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			body := fmt.Sprintf(`{"device_id":%q,"recipient_user_id":%q,"recipient_device_id":%q,"client_message_id":%q,"protocol":"olm","protocol_version":1,"message_type":0,"ciphertext":"Y2lwaGVydGV4dA"}`, aDevice.String(), b.ID.String(), bDevice.String(), uuid.NewString())
			rec := doJSON(echoA, http.MethodPost, "/api/dm/messages", body)
			if rec.Code != http.StatusCreated {
				failures <- fmt.Sprintf("A->B status=%d body=%s", rec.Code, rec.Body.String())
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			body := fmt.Sprintf(`{"device_id":%q,"recipient_user_id":%q,"recipient_device_id":%q,"client_message_id":%q,"protocol":"olm","protocol_version":1,"message_type":0,"ciphertext":"Y2lwaGVydGV4dA"}`, bDevice.String(), a.ID.String(), aDevice.String(), uuid.NewString())
			rec := doJSON(echoB, http.MethodPost, "/api/dm/messages", body)
			if rec.Code != http.StatusCreated {
				failures <- fmt.Sprintf("B->A status=%d body=%s", rec.Code, rec.Body.String())
			}
		}()
	}
	close(start)
	wg.Wait()
	close(failures)
	var got []string
	for failure := range failures {
		got = append(got, failure)
	}
	if len(got) > 0 {
		t.Fatalf("%d/%d sends failed; first failures: %v", len(got), pairs*2, got[:min(3, len(got))])
	}
}
