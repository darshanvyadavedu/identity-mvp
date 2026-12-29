package endpoints

import (
	"net/http"

	"user-authentication/app/services"
	"user-authentication/lib/db"
	"user-authentication/lib/web"
)

type sessionEndpoint struct {
	svc services.SessionServiceInterface
}

// SessionEndpointOption configures a sessionEndpoint.
type SessionEndpointOption func(*sessionEndpoint)

// ConfigureSessionService overrides the default service (for testing).
func ConfigureSessionService(svc services.SessionServiceInterface) SessionEndpointOption {
	return func(e *sessionEndpoint) { e.svc = svc }
}

// CreateSessionEndpoint returns an httprouter-compatible handler for POST /api/sessions.
func CreateSessionEndpoint(opts ...SessionEndpointOption) func(*web.Request) web.Response {
	e := &sessionEndpoint{svc: services.NewSessionService()}
	for _, opt := range opts {
		opt(e)
	}
	return e.createSession
}

func (e *sessionEndpoint) createSession(req *web.Request) web.Response {
	userID := req.Header("X-User-ID")
	if userID == "" {
		return web.ErrBadRequest("X-User-ID header is required")
	}

	var body struct {
		BiometricConsent struct {
			Accepted      bool   `json:"accepted"`
			PolicyVersion string `json:"policyVersion"`
		} `json:"biometricConsent"`
	}
	// An empty body is the same as no consent: the service answers with the code for it.
	_ = req.DecodeBody(&body)

	result, svcErr := e.svc.CreateSession(req.Context(), db.Get(), &services.CreateSessionParams{
		UserID:          userID,
		ConsentAccepted: body.BiometricConsent.Accepted,
		PolicyVersion:   body.BiometricConsent.PolicyVersion,
		ClientIP:        req.Header("X-Client-IP"),
	})
	if svcErr != nil {
		return web.ErrWithCode(svcErr.Code(), svcErr.Description(), svcErr.HttpStatus())
	}

	resp := map[string]string{
		"sessionId":         result.SessionID,
		"providerSessionId": result.ProviderSessionID,
		"provider":          result.Provider,
		"userId":            result.UserID,
	}
	if result.AuthToken != "" {
		resp["authToken"] = result.AuthToken
	}

	return web.NewResponse(resp, true, http.StatusCreated, web.API_V1)
}

// RevokeConsentEndpoint returns a handler for DELETE /api/sessions/consent.
func RevokeConsentEndpoint(opts ...SessionEndpointOption) func(*web.Request) web.Response {
	e := &sessionEndpoint{svc: services.NewSessionService()}
	for _, opt := range opts {
		opt(e)
	}
	return e.revokeConsent
}

func (e *sessionEndpoint) revokeConsent(req *web.Request) web.Response {
	userID := req.Header("X-User-ID")
	if userID == "" {
		return web.ErrBadRequest("X-User-ID header is required")
	}
	if svcErr := e.svc.RevokeConsent(req.Context(), db.Get(), userID); svcErr != nil {
		return web.ErrWithCode(svcErr.Code(), svcErr.Description(), svcErr.HttpStatus())
	}
	return web.NewResponse(map[string]any{"revoked": true}, true, http.StatusOK, web.API_V1)
}

// DeleteIDDataEndpoint returns a handler for DELETE /api/sessions/data.
func DeleteIDDataEndpoint(opts ...SessionEndpointOption) func(*web.Request) web.Response {
	e := &sessionEndpoint{svc: services.NewSessionService()}
	for _, opt := range opts {
		opt(e)
	}
	return e.deleteIDData
}

func (e *sessionEndpoint) deleteIDData(req *web.Request) web.Response {
	userID := req.Header("X-User-ID")
	if userID == "" {
		return web.ErrBadRequest("X-User-ID header is required")
	}
	if svcErr := e.svc.DeleteIDData(req.Context(), db.Get(), userID); svcErr != nil {
		return web.ErrWithCode(svcErr.Code(), svcErr.Description(), svcErr.HttpStatus())
	}
	return web.NewResponse(map[string]any{"deleted": true}, true, http.StatusOK, web.API_V1)
}
