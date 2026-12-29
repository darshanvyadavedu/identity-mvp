package endpoints

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"gorm.io/gorm"

	"user-authentication/app/services"
	"user-authentication/lib/db"
	"user-authentication/lib/web"
)

type retentionEndpoint struct {
	purge func(ctx context.Context, db *gorm.DB, now time.Time) error
}

// RetentionEndpointOption configures a retentionEndpoint.
type RetentionEndpointOption func(*retentionEndpoint)

// ConfigureRetentionPurge replaces the clean-up (for testing).
func ConfigureRetentionPurge(purge func(ctx context.Context, db *gorm.DB, now time.Time) error) RetentionEndpointOption {
	return func(e *retentionEndpoint) { e.purge = purge }
}

// RetentionEndpoint returns the handler for POST /internal/retention. A failure is a
// 500, so Cloud Scheduler records it and tries again.
func RetentionEndpoint(opts ...RetentionEndpointOption) web.Endpoint {
	e := &retentionEndpoint{purge: func(ctx context.Context, db *gorm.DB, now time.Time) error {
		return services.CleanUp(ctx, db, services.ActiveFace(), now)
	}}
	for _, opt := range opts {
		opt(e)
	}
	return func(req *web.Request) web.Response {
		if err := e.purge(req.Context(), db.Get(), time.Now()); err != nil {
			slog.ErrorContext(req.Context(), "[retention] purge failed", "error", err.Error())
			return web.ErrInternalServerError("clean-up failed")
		}
		return web.NewResponse(map[string]any{"done": true}, true, http.StatusOK, web.API_V1)
	}
}
