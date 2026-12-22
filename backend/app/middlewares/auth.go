package middlewares

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"user-authentication/app/repositories"
	"user-authentication/config"
	"user-authentication/lib/db"
	"user-authentication/lib/web"
)

// JWTAuth checks the app token oauth-service issued (HS256, signed with JWT_SECRET) from
// Authorization: Bearer. The token's "id" claim (public.users.user_id) becomes X-User-ID for
// the endpoints, replacing anything the caller sent, so no one can act as another user.
func JWTAuth(next web.Endpoint) web.Endpoint {
	return func(req *web.Request) web.Response {
		token, ok := strings.CutPrefix(req.Header("Authorization"), "Bearer ")
		if !ok {
			return web.ErrWithStatus("authorization required", http.StatusUnauthorized)
		}
		userID, email, err := verify(token, config.Get().JWTSecret)
		if err != nil {
			slog.WarnContext(req.Context(), "rejected token", "error", err)
			return web.ErrWithStatus("invalid or expired token", http.StatusUnauthorized)
		}
		req.SetHeader("X-User-ID", userID)
		if err := repositories.EnsureUser(db.Get(), userID, email); err != nil {
			slog.ErrorContext(req.Context(), "ensuring user row", "error", err)
		}
		return next(req)
	}
}

// verify returns the user ID ("id") and email ("sub") from an oauth-service token.
func verify(token, secret string) (string, string, error) {
	if secret == "" {
		return "", "", errors.New("JWT_SECRET is not set")
	}
	var claims struct {
		jwt.RegisteredClaims
		ID string `json:"id"`
	}
	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) { return []byte(secret), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil {
		return "", "", err
	}
	id, err := uuid.Parse(claims.ID)
	if err != nil {
		return "", "", errors.New(`"id" claim is not a UUID`)
	}
	return id.String(), claims.Subject, nil
}
