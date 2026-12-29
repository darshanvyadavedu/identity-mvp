package azure

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"user-authentication/lib/provider"
)

func TestDeleteLivenessSession(t *testing.T) {
	for status, ok := range map[int]bool{http.StatusNoContent: true, http.StatusNotFound: true, http.StatusInternalServerError: false} {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.Method + " " + r.URL.Path
			w.WriteHeader(status)
		}))
		c := &faceClient{endpoint: srv.URL, key: "k"}
		err := c.deleteLivenessSession(context.Background(), "abc-123")
		srv.Close()
		if want := "DELETE /face/v1.2/detectLiveness-sessions/abc-123"; got != want {
			t.Errorf("called %q, want %q", got, want)
		}
		if (err == nil) != ok {
			t.Errorf("status %d: error %v", status, err)
		}
	}
}

// A template that is already gone counts as deleted, so deleting can be tried again.
func TestDeleteFace(t *testing.T) {
	for status, ok := range map[int]bool{http.StatusOK: true, http.StatusNotFound: true, http.StatusInternalServerError: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		err := (&faceClient{endpoint: srv.URL, key: "k"}).deleteFace(context.Background(), "list", "face")
		srv.Close()
		if (err == nil) != ok {
			t.Errorf("status %d: error %v", status, err)
		}
	}
}

func TestLivenessResultOfAGoneSession(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := &faceClient{endpoint: srv.URL, key: "k"}
	if _, err := c.getLivenessResult(context.Background(), "abc"); !errors.Is(err, provider.ErrSessionGone) {
		t.Errorf("got %v", err)
	}
}
