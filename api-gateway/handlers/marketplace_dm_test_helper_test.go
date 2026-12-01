package handlers

import (
	"github.com/go-playground/validator/v10"
	"github.com/labstack/echo/v4"

	"github.com/pratamaWahyuadi/mokibox/api-gateway/middleware"
	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

// newDMTestEcho mirrors the helper in dm_test.go. Marketplace tests use it for
// authenticated requests even though this branch does not ship DM routes.
func newDMTestEcho(user db.User, method, path string, handler echo.HandlerFunc) *echo.Echo {
	e := echo.New()
	e.Validator = testValidator{v: validator.New()}
	e.Use(middleware.Authenticate(middleware.AuthenticateConfig{
		Verifier: testVerifier{sub: "test-sub"},
		Queries:  testUserStore{user: user},
	}))
	e.Add(method, path, handler)
	return e
}
