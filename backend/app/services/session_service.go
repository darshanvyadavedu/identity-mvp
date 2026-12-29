package services

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"user-authentication/app/models"
	"user-authentication/app/repositories"
	dbmodels "user-authentication/app/repositories/db_models"
	"user-authentication/config"
	"user-authentication/lib/provider"

	"gorm.io/gorm"
)

// MaxAttemptsPerDay is the default daily limit; config AttemptsPerDay overrides it.
const MaxAttemptsPerDay = config.DefaultAttemptsPerDay

// CreateSessionParams holds the input for CreateSession.
type CreateSessionParams struct {
	UserID string
	// The biometric consent the user just gave. Nothing is captured without it.
	ConsentAccepted bool
	PolicyVersion   string
	ClientIP        string
}

// CreateSessionResult holds the output for CreateSession.
type CreateSessionResult struct {
	SessionID         string
	ProviderSessionID string
	AuthToken         string // Azure only; empty for AWS
	Provider          string
	UserID            string
}

// SessionServiceInterface defines the contract for session operations.
type SessionServiceInterface interface {
	CreateSession(ctx context.Context, db *gorm.DB, params *CreateSessionParams) (*CreateSessionResult, ServiceErrorInterface)
	// RevokeConsent withdraws the user's biometric consent and deletes their face template.
	// Their verified status stays until the ID expires; it holds no biometric data.
	// The app now offers DeleteIDData; older apps still call this.
	RevokeConsent(ctx context.Context, db *gorm.DB, userID string) ServiceErrorInterface
	// DeleteIDData deletes everything an ID check kept about the user, the face template
	// included, and withdraws their consent. They are no longer verified.
	DeleteIDData(ctx context.Context, db *gorm.DB, userID string) ServiceErrorInterface
}

type sessionService struct {
	sessionRepo repositories.VerificationSessionRepoInterface
	checkRepo   repositories.BiometricCheckRepoInterface
	auditRepo   repositories.AuditRepoInterface
	consentRepo repositories.BiometricConsentRepoInterface
	face        provider.FaceProvider
	isVerified  func(db *gorm.DB, userID string, now time.Time) (bool, error)
	now         func() time.Time
}

// SessionServiceOption configures a sessionService.
type SessionServiceOption func(*sessionService)

// NewSessionService returns a new SessionServiceInterface with default dependencies.
func NewSessionService(opts ...SessionServiceOption) SessionServiceInterface {
	svc := &sessionService{
		sessionRepo: repositories.NewVerificationSessionRepo(),
		checkRepo:   repositories.NewBiometricCheckRepo(),
		auditRepo:   repositories.NewAuditRepo(),
		consentRepo: repositories.NewBiometricConsentRepo(),
		face:        ActiveFace(),
		isVerified:  repositories.IsVerified,
		now:         time.Now,
	}
	for _, opt := range opts {
		opt(svc)
	}
	return svc
}

func ConfigureSessionRepo(r repositories.VerificationSessionRepoInterface) SessionServiceOption {
	return func(s *sessionService) { s.sessionRepo = r }
}

func ConfigureSessionCheckRepo(r repositories.BiometricCheckRepoInterface) SessionServiceOption {
	return func(s *sessionService) { s.checkRepo = r }
}

func ConfigureSessionAuditRepo(r repositories.AuditRepoInterface) SessionServiceOption {
	return func(s *sessionService) { s.auditRepo = r }
}

func ConfigureSessionConsentRepo(r repositories.BiometricConsentRepoInterface) SessionServiceOption {
	return func(s *sessionService) { s.consentRepo = r }
}

func ConfigureSessionFace(f provider.FaceProvider) SessionServiceOption {
	return func(s *sessionService) { s.face = f }
}

// ConfigureSessionVerifiedCheck replaces the "already verified?" lookup (for testing).
func ConfigureSessionVerifiedCheck(f func(db *gorm.DB, userID string, now time.Time) (bool, error)) SessionServiceOption {
	return func(s *sessionService) { s.isVerified = f }
}

func ConfigureSessionClock(now func() time.Time) SessionServiceOption {
	return func(s *sessionService) { s.now = now }
}

func (svc *sessionService) CreateSession(ctx context.Context, db *gorm.DB, params *CreateSessionParams) (*CreateSessionResult, ServiceErrorInterface) {
	provider := string(config.Get().Provider)
	now := svc.now()

	// 1. Written consent first: no face or ID is captured without it.
	text, known := ConsentText(params.PolicyVersion)
	if !params.ConsentAccepted || !known || !acceptedPolicy(params.PolicyVersion) {
		return nil, ErrCoded(CodeConsentRequired,
			"Please read and accept the biometric consent (version "+CurrentPolicyVersion+") to continue.",
			http.StatusBadRequest)
	}

	// 2. Nothing to do for a user who is already verified.
	verified, err := svc.isVerified(db, params.UserID, now)
	if err != nil {
		return nil, ErrInternalServer("check verification: " + err.Error())
	}
	if verified {
		return nil, ErrCoded(CodeAlreadyVerified, "Your ID is already verified.", http.StatusConflict)
	}

	// 3. A few tries a day, so the checks can't be probed.
	attempts, err := svc.sessionRepo.CountSince(db, params.UserID, now.Add(-24*time.Hour))
	if err != nil {
		return nil, ErrInternalServer("count attempts: " + err.Error())
	}
	if limit := config.Get().AttemptsPerDay; limit > 0 && attempts >= int64(limit) {
		return nil, ErrCoded(CodeTooManyAttempts,
			"Too many verification attempts. Please try again in 24 hours.", http.StatusTooManyRequests)
	}

	// 4. Create provider liveness session.
	providerSession, err := svc.face.CreateLivenessSession(ctx, params.UserID)
	if err != nil {
		return nil, ErrBadGateway("create liveness session: " + err.Error())
	}

	// 5. Consent, session and liveness check are saved together.
	var session *models.VerificationSession
	err = db.Transaction(func(tx *gorm.DB) error {
		consent := &dbmodels.BiometricConsent{
			UserID:          params.UserID,
			PolicyVersion:   params.PolicyVersion,
			ConsentTextHash: consentTextHash(text),
			ConsentedAt:     now,
		}
		if params.ClientIP != "" {
			consent.ClientIP = &params.ClientIP
		}
		if err := svc.consentRepo.Create(tx, consent); err != nil {
			return err
		}
		var err error
		session, err = svc.sessionRepo.Create(tx, &models.VerificationSession{
			UserID:            params.UserID,
			Provider:          provider,
			ProviderSessionID: providerSession.ProviderSessionID,
			Status:            models.SessionStatusPending,
			DecisionStatus:    models.DecisionStatusPending,
			ConsentID:         consent.ConsentID,
		})
		if err != nil {
			return err
		}
		_, err = svc.checkRepo.Create(tx, &models.BiometricCheck{
			SessionID:     session.SessionID,
			UserID:        params.UserID,
			EntityType:    models.EntityTypeLiveness,
			Status:        models.CheckStatusPending,
			AttemptNumber: int(attempts) + 1,
		})
		return err
	})
	if err != nil {
		return nil, ErrInternalServer("save session: " + err.Error())
	}

	// 6. Audit log (best-effort, no personal data).
	details, _ := json.Marshal(map[string]any{
		"provider":      provider,
		"policyVersion": params.PolicyVersion,
		"attempt":       attempts + 1,
	})
	_ = svc.auditRepo.Create(db, &models.AuditLog{
		UserID:    params.UserID,
		Action:    "liveness_session_created",
		SessionID: session.SessionID,
		Details:   details,
	})

	return &CreateSessionResult{
		SessionID:         session.SessionID,
		ProviderSessionID: providerSession.ProviderSessionID,
		AuthToken:         providerSession.AuthToken,
		Provider:          provider,
		UserID:            params.UserID,
	}, nil
}

func (svc *sessionService) RevokeConsent(ctx context.Context, db *gorm.DB, userID string) ServiceErrorInterface {
	faceIDs, err := svc.consentRepo.Revoke(db, userID, svc.now())
	if err != nil {
		return ErrInternalServer("revoke consent: " + err.Error())
	}
	collectionID := config.Get().CollectionID()
	for _, id := range faceIDs {
		if err := svc.face.DeleteFace(ctx, collectionID, id); err != nil {
			return ErrBadGateway("delete face template: " + err.Error())
		}
	}
	details, _ := json.Marshal(map[string]any{"faceTemplatesDeleted": len(faceIDs)})
	_ = svc.auditRepo.Create(db, &models.AuditLog{UserID: userID, Action: "biometric_consent_revoked", Details: details})
	return nil
}

func (svc *sessionService) DeleteIDData(ctx context.Context, db *gorm.DB, userID string) ServiceErrorInterface {
	faceIDs, err := repositories.FaceTemplates(db, userID)
	if err != nil {
		return ErrInternalServer("read face templates: " + err.Error())
	}
	// The provider first: if it fails nothing has changed here, and the user can try again.
	collectionID := config.Get().CollectionID()
	for _, id := range faceIDs {
		if err := svc.face.DeleteFace(ctx, collectionID, id); err != nil {
			return ErrBadGateway("delete face template: " + err.Error())
		}
	}
	if err := repositories.DeleteIdentityData(db, userID, svc.now()); err != nil {
		return ErrInternalServer("delete ID data: " + err.Error())
	}
	details, _ := json.Marshal(map[string]any{"faceTemplatesDeleted": len(faceIDs)})
	_ = svc.auditRepo.Create(db, &models.AuditLog{UserID: userID, Action: "id_data_deleted", Details: details})
	return nil
}
