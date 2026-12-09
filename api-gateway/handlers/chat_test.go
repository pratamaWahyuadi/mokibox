package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/shared"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

func TestChatIssueToken(t *testing.T) {
	secret := strings.Repeat("s", 32)
	h := NewChatHandler(secret, "iss", "aud", 60*time.Second)
	fixed := time.Now()
	h.now = func() time.Time { return fixed }

	e := echo.New()
	e.POST("/api/chat/token", h.IssueToken,
		func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				if c.Request().Header.Get("X-Test-User") != "" {
					c.Set("auth.currentUser", &db.User{ZitadelID: "123ABC", IsActive: true})
				}
				return next(c)
			}
		})

	req := httptest.NewRequest(http.MethodPost, "/api/chat/token", nil)
	req.Header.Set("X-Test-User", "1")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Data struct {
			Token     string `json:"token"`
			Localpart string `json:"matrix_localpart"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.Localpart != "123abc" {
		t.Errorf("localpart = %q", body.Data.Localpart)
	}
	c, err := shared.VerifyChatJWT(body.Data.Token, "iss", "aud", secret, fixed)
	if err != nil || c.Sub != "123ABC" {
		t.Fatalf("verify: %v %+v", err, c)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("missing no-store")
	}

	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/chat/token", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no user: status = %d", rec.Code)
	}
}
