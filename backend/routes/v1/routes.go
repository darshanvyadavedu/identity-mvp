package v1

import (
	"fmt"
	"net/http"

	"user-authentication/app/endpoints"
	appmiddlewares "user-authentication/app/middlewares"
	"user-authentication/config"
	"user-authentication/lib/web"
	"user-authentication/lib/web/middlewares"

	"github.com/julienschmidt/httprouter"
)

var commonMiddlewares = []web.Middleware{middlewares.CORS, appmiddlewares.JWTAuth}

// Init registers all v1 API routes. Provider selection and client wiring happen
// automatically inside each service via config.
func Init(router *httprouter.Router) {
	provider := string(config.Get().Provider)

	router.GET("/", func(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "Identity Verification API (provider: %s)\n\n"+
			"  POST /api/sessions                                        — create liveness session (needs biometric consent)\n"+
			"  DELETE /api/sessions/consent                              — withdraw biometric consent, delete face template\n"+
			"  DELETE /api/sessions/data                                 — delete all ID data; no longer verified\n"+
			"  DELETE /api/sessions/details                              — delete the saved details from the ID\n"+
			"  GET  /api/sessions/details                                — what is verified and kept about the caller\n"+
			"  GET  /api/sessions/:sessionId/result                      — fetch liveness result\n"+
			"  POST /api/documents                                       — upload ID document\n"+
			"  POST /api/sessions/:sessionId/consent                     — store consent & verified data\n\n"+
			"  Profession verification:\n"+
			"  POST /api/professions                                     — start profession verification\n"+
			"  POST /api/profession/:verificationId/submit/email         — submit work email (sends OTP)\n"+
			"  POST /api/profession/:verificationId/confirm/email        — confirm OTP\n"+
			"  POST /api/profession/:verificationId/submit/document      — upload license/certificate\n"+
			"  POST /api/profession/:verificationId/submit/portfolio     — submit portfolio URL\n"+
			"  GET  /api/profession/:verificationId/status               — get verification status\n"+
			"  GET  /api/profession/:verificationId/linkedin/auth-url    — get LinkedIn OAuth URL\n"+
			"  POST /api/profession/:verificationId/linkedin/callback    — handle LinkedIn callback\n",
			provider)
	})

	router.POST("/api/sessions",
		web.Serve(commonMiddlewares, endpoints.CreateSessionEndpoint()))

	router.DELETE("/api/sessions/consent",
		web.Serve(commonMiddlewares, endpoints.RevokeConsentEndpoint()))

	router.DELETE("/api/sessions/data",
		web.Serve(commonMiddlewares, endpoints.DeleteIDDataEndpoint()))

	router.DELETE("/api/sessions/details",
		web.Serve(commonMiddlewares, endpoints.DeleteSavedDetailsEndpoint()))

	// GET /api/sessions/details
	router.GET("/api/sessions/:sessionId",
		web.Serve(commonMiddlewares, endpoints.VerificationSummaryEndpoint()))

	router.GET("/api/sessions/:sessionId/result",
		web.Serve(commonMiddlewares, endpoints.GetLivenessResultEndpoint()))

	router.POST("/api/documents",
		web.Serve(commonMiddlewares, endpoints.UploadDocumentEndpoint()))

	router.POST("/api/sessions/:sessionId/consent",
		web.Serve(commonMiddlewares, endpoints.StoreConsentEndpoint()))

	// Deletes captures that are past their time. Cloud Scheduler calls it every few
	// minutes. There is no app token here: Cloud Run lets in only the accounts allowed to
	// call this service, and the gateway does not forward /internal.
	router.POST("/internal/retention", web.Serve(nil, endpoints.RetentionEndpoint()))

	// ── Profession verification ────────────────────────────────────────────────
	router.POST("/api/professions",
		web.Serve(commonMiddlewares, endpoints.StartProfessionVerificationEndpoint()))

	router.POST("/api/profession/:verificationId/submit/email",
		web.Serve(commonMiddlewares, endpoints.SubmitWorkEmailEndpoint()))

	router.POST("/api/profession/:verificationId/confirm/email",
		web.Serve(commonMiddlewares, endpoints.ConfirmEmailEndpoint()))

	router.POST("/api/profession/:verificationId/submit/document",
		web.Serve(commonMiddlewares, endpoints.SubmitProfessionDocumentEndpoint()))

	router.POST("/api/profession/:verificationId/submit/portfolio",
		web.Serve(commonMiddlewares, endpoints.SubmitPortfolioEndpoint()))

	router.GET("/api/profession/:verificationId/status",
		web.Serve(commonMiddlewares, endpoints.GetProfessionStatusEndpoint()))

	router.GET("/api/profession/:verificationId/linkedin/auth-url",
		web.Serve(commonMiddlewares, endpoints.LinkedInAuthURLEndpoint()))

	router.POST("/api/profession/:verificationId/linkedin/callback",
		web.Serve(commonMiddlewares, endpoints.LinkedInCallbackEndpoint()))
}
