package endpoints

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"gorm.io/gorm"

	"user-authentication/app/services"
	"user-authentication/lib/web"
)

type recordingDocuments struct {
	got *services.UploadDocumentParams
}

func (r *recordingDocuments) UploadDocument(_ context.Context, _ *gorm.DB, p *services.UploadDocumentParams) (*services.UploadDocumentResult, services.ServiceErrorInterface) {
	r.got = p
	return &services.UploadDocumentResult{}, nil
}

// Not sending the choice (an older app) differs from choosing to keep nothing.
func TestUploadPassesTheDetailsChoice(t *testing.T) {
	for name, tc := range map[string]struct {
		sent *string
		want *[]string
	}{
		"older app": {nil, nil},
		"nothing":   {new(string), &[]string{}},
		"two":       {ptr("first_name,dob"), &[]string{"first_name", "dob"}},
	} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("sessionId", "s1")
		if tc.sent != nil {
			_ = form.WriteField("saveDetails", *tc.sent)
		}
		file, _ := form.CreateFormFile("file", "id.jpg")
		_, _ = file.Write([]byte("jpeg"))
		_ = form.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/documents", &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("X-User-ID", "u1")

		svc, rec := &recordingDocuments{}, httptest.NewRecorder()
		web.Serve(nil, (&documentEndpoint{svc: svc}).uploadDocument)(rec, req, nil)
		if rec.Code != http.StatusOK || !reflect.DeepEqual(svc.got.Details, tc.want) {
			t.Errorf("%s: status %d, details %v", name, rec.Code, svc.got)
		}
	}
}

func ptr(s string) *string { return &s }
