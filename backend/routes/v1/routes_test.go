package v1

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/julienschmidt/httprouter"
)

// Registering the routes panics on a path conflict, so this catches one before deploy.
func TestRoutes(t *testing.T) {
	r := httprouter.New()
	Init(r)
	if h, _, _ := r.Lookup(http.MethodDelete, "/api/sessions/consent"); h == nil {
		t.Fatal("DELETE /api/sessions/consent is not routed")
	}
	if h, _, _ := r.Lookup(http.MethodPost, "/internal/retention"); h == nil {
		t.Fatal("POST /internal/retention is not routed")
	}
	// The raw face image is no longer served.
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions/abc/liveness-image", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("liveness-image: status %d, want 404", rec.Code)
	}
}
