package endpoints

import (
	"net/http"
	"time"

	"user-authentication/app/services"
	"user-authentication/lib/db"
	"user-authentication/lib/web"
)

type consentEndpoint struct {
	svc services.ConsentServiceInterface
}

// ConsentEndpointOption configures a consentEndpoint.
type ConsentEndpointOption func(*consentEndpoint)

// ConfigureConsentService overrides the default service (for testing).
func ConfigureConsentService(svc services.ConsentServiceInterface) ConsentEndpointOption {
	return func(e *consentEndpoint) { e.svc = svc }
}

// StoreConsentEndpoint returns an httprouter-compatible handler for POST /api/sessions/:sessionId/consent.
func StoreConsentEndpoint(opts ...ConsentEndpointOption) func(*web.Request) web.Response {
	e := &consentEndpoint{svc: services.NewConsentService()}
	for _, opt := range opts {
		opt(e)
	}
	return e.storeConsent
}

func (e *consentEndpoint) storeConsent(req *web.Request) web.Response {
	userID := req.Header("X-User-ID")
	if userID == "" {
		return web.ErrBadRequest("X-User-ID header is required")
	}

	sessionID := req.Param("sessionId")

	var body struct {
		Fields []string `json:"fields"`
	}
	if err := req.DecodeBody(&body); err != nil {
		return web.ErrBadRequest("invalid JSON body")
	}
	if len(body.Fields) == 0 {
		return web.ErrBadRequest("at least one field must be consented")
	}

	result, svcErr := e.svc.StoreConsent(req.Context(), db.Get(), &services.StoreConsentParams{
		SessionID: sessionID,
		UserID:    userID,
		Fields:    body.Fields,
	})
	if svcErr != nil {
		return web.ErrWithCode(svcErr.Code(), svcErr.Description(), svcErr.HttpStatus())
	}

	return web.NewResponse(map[string]any{
		"stored": result.Stored,
	}, true, http.StatusOK, web.API_V1)
}

// DeleteSavedDetailsEndpoint deletes the details from the ID the caller chose to keep.
func DeleteSavedDetailsEndpoint(opts ...ConsentEndpointOption) func(*web.Request) web.Response {
	e := &consentEndpoint{svc: services.NewConsentService()}
	for _, opt := range opts {
		opt(e)
	}
	return e.deleteSavedDetails
}

func (e *consentEndpoint) deleteSavedDetails(req *web.Request) web.Response {
	userID := req.Header("X-User-ID")
	if userID == "" {
		return web.ErrBadRequest("X-User-ID header is required")
	}
	if svcErr := e.svc.DeleteSavedDetails(db.Get(), userID); svcErr != nil {
		return web.ErrWithCode(svcErr.Code(), svcErr.Description(), svcErr.HttpStatus())
	}
	return web.NewResponse(map[string]any{"deleted": true}, true, http.StatusOK, web.API_V1)
}

// VerificationSummaryEndpoint returns a handler for GET /api/sessions/details: what is
// verified and kept about the caller. The router can't hold a fixed path next to
// :sessionId, so any other ID is answered with 404 here.
func VerificationSummaryEndpoint(opts ...ConsentEndpointOption) func(*web.Request) web.Response {
	e := &consentEndpoint{svc: services.NewConsentService()}
	for _, opt := range opts {
		opt(e)
	}
	return e.verificationSummary
}

func (e *consentEndpoint) verificationSummary(req *web.Request) web.Response {
	if req.Param("sessionId") != "details" {
		return web.ErrWithCode("NOT_FOUND", "not found", http.StatusNotFound)
	}
	userID := req.Header("X-User-ID")
	if userID == "" {
		return web.ErrBadRequest("X-User-ID header is required")
	}
	s, svcErr := e.svc.VerificationSummary(db.Get(), userID)
	if svcErr != nil {
		return web.ErrWithCode(svcErr.Code(), svcErr.Description(), svcErr.HttpStatus())
	}
	saved := s.SavedFields
	if saved == nil {
		saved = []string{}
	}
	return web.NewResponse(map[string]any{
		"verified":     s.Verified,
		"verifiedOn":   dateOnly(s.VerifiedAt),
		"expiresOn":    dateOnly(s.ExpiresAt),
		"documentType": s.DocumentType,
		"claims":       map[string]any{"state": s.State, "city": s.City},
		"savedDetails": saved,
		"faceTemplate": s.FaceTemplate,
	}, true, http.StatusOK, web.API_V1)
}

// dateOnly is YYYY-MM-DD, or empty.
func dateOnly(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format("2006-01-02")
}
