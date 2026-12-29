package azure

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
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
