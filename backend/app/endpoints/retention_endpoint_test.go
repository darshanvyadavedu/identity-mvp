package endpoints

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gorm.io/gorm"

	"user-authentication/lib/web"
)

func TestRetentionEndpoint(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{{nil, http.StatusOK}, {errors.New("db down"), http.StatusInternalServerError}} {
		handler := web.Serve(nil, RetentionEndpoint(ConfigureRetentionPurge(
			func(context.Context, *gorm.DB, time.Time) error { return tc.err })))
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodPost, "/internal/retention", nil), nil)
		if rec.Code != tc.want {
			t.Errorf("purge error %v: status %d, want %d", tc.err, rec.Code, tc.want)
		}
	}
}
