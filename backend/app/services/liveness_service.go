package services

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"user-authentication/app/models"
	"user-authentication/app/repositories"
	"user-authentication/lib/provider"

	"gorm.io/gorm"
)

// GetLivenessResultParams holds the input for GetLivenessResult.
type GetLivenessResultParams struct {
	SessionID string
	UserID    string
}

// GetLivenessResultOutput holds the output for GetLivenessResult.
type GetLivenessResultOutput struct {
	SessionID          string
	Complete           bool   // false = still in progress; caller should return status as-is
	Passed             bool   // true only when verdict == "live"
	LivenessStatus     string // raw provider status
	LivenessConfidence float64
}

// LivenessServiceInterface defines the contract for liveness operations.
type LivenessServiceInterface interface {
	GetLivenessResult(ctx context.Context, db *gorm.DB, params *GetLivenessResultParams) (*GetLivenessResultOutput, ServiceErrorInterface)
}

type livenessService struct {
	sessionRepo repositories.VerificationSessionRepoInterface
	checkRepo   repositories.BiometricCheckRepoInterface
	auditRepo   repositories.AuditRepoInterface
	face        provider.FaceProvider
}

// LivenessServiceOption configures a livenessService.
type LivenessServiceOption func(*livenessService)

// NewLivenessService returns a new LivenessServiceInterface with default dependencies.
func NewLivenessService(opts ...LivenessServiceOption) LivenessServiceInterface {
	svc := &livenessService{
		sessionRepo: repositories.NewVerificationSessionRepo(),
		checkRepo:   repositories.NewBiometricCheckRepo(),
		auditRepo:   repositories.NewAuditRepo(),
		face:        ActiveFace(),
	}
	for _, opt := range opts {
		opt(svc)
	}
	return svc
}

func ConfigureLivenessSessionRepo(r repositories.VerificationSessionRepoInterface) LivenessServiceOption {
	return func(s *livenessService) { s.sessionRepo = r }
}

func ConfigureLivenessCheckRepo(r repositories.BiometricCheckRepoInterface) LivenessServiceOption {
	return func(s *livenessService) { s.checkRepo = r }
}

func ConfigureLivenessFace(f provider.FaceProvider) LivenessServiceOption {
	return func(s *livenessService) { s.face = f }
}

func ConfigureLivenessAuditRepo(r repositories.AuditRepoInterface) LivenessServiceOption {
	return func(s *livenessService) { s.auditRepo = r }
}

// recordedResult answers from what was saved when the selfie was decided.
func (svc *livenessService) recordedResult(db *gorm.DB, session *models.VerificationSession) (*GetLivenessResultOutput, ServiceErrorInterface) {
	if session.FailureReason == CodeSessionExpired {
		return nil, errSessionExpired()
	}
	check, err := svc.checkRepo.GetBySessionAndType(db, session.SessionID, models.EntityTypeLiveness)
	if err != nil {
		return nil, ErrInternalServer("liveness check record not found")
	}
	var saved models.LivenessEntityValue
	_ = json.Unmarshal(check.EntityValue, &saved)
	return &GetLivenessResultOutput{
		SessionID:          session.SessionID,
		Complete:           true,
		Passed:             check.Status == models.CheckStatusSucceeded,
		LivenessStatus:     string(check.Status),
		LivenessConfidence: saved.Confidence * 100,
	}, nil
}

func (svc *livenessService) GetLivenessResult(ctx context.Context, db *gorm.DB, params *GetLivenessResultParams) (*GetLivenessResultOutput, ServiceErrorInterface) {
	// 1. Load the verification session.
	session, err := svc.sessionRepo.GetBySessionAndUser(db, params.SessionID, params.UserID)
	if err != nil {
		return nil, ErrNotFound("session not found")
	}

	// A decided selfie is not read again. That would store the image once more, restart
	// its time limit, and reopen a session that has ended.
	if session.Status != models.SessionStatusPending {
		return svc.recordedResult(db, session)
	}

	// Too old, as the clean-up would find it: nothing may be captured into it any more.
	if time.Since(session.CreatedAt) > CaptureLimit+captureGrace {
		_ = svc.sessionRepo.Finish(db, params.SessionID, string(models.DecisionStatusFailed), "", CodeSessionExpired)
		return nil, errSessionExpired()
	}

	// 2. Poll the provider for liveness result.
	result, err := svc.face.GetLivenessResult(ctx, session.ProviderSessionID)
	if err != nil {
		return nil, ErrBadGateway("get liveness results: " + err.Error())
	}

	// 3. If still in progress, return early — no DB writes.
	if !result.Complete {
		return &GetLivenessResultOutput{
			SessionID:      params.SessionID,
			Complete:       false,
			LivenessStatus: result.ProviderStatus,
		}, nil
	}

	verdict := result.Verdict
	confidence := result.Confidence

	checkStatus := models.CheckStatusPending
	sessionStatus := models.SessionStatusPending
	decisionStatus := models.DecisionStatusPending

	switch verdict {
	case "live":
		checkStatus = models.CheckStatusSucceeded
		sessionStatus = models.SessionStatusLivenessPassed
		decisionStatus = models.DecisionStatusPending
	case "failed":
		checkStatus = models.CheckStatusFailed
		sessionStatus = models.SessionStatusLivenessFailed
		decisionStatus = models.DecisionStatusFailed
	}

	// 4. Find the biometric check for this session.
	check, _ := svc.checkRepo.GetBySessionAndType(db, params.SessionID, models.EntityTypeLiveness)

	// 5. Save entity value + reference image.
	if check != nil {
		entityJSON, _ := json.Marshal(models.LivenessEntityValue{
			Verdict:    verdict,
			Confidence: confidence / 100.0,
		})
		// The face image is kept only to match it against the ID, and only if the check passed.
		// The provider's raw answer is never stored.
		var refImg *string
		if verdict == "live" {
			refImg = &result.ReferenceImage
		}
		err = svc.checkRepo.UpdateEntityValue(db, check.CheckID, entityJSON, nil, refImg)
		if err != nil {
			return nil, ErrInternalServer("save liveness result: " + err.Error())
		}
		_ = svc.checkRepo.UpdateStatus(db, check.CheckID, checkStatus)
	}

	// 6. Update verification session. A failed check ends it and deletes what was captured.
	if verdict == "failed" {
		_ = svc.sessionRepo.Finish(db, params.SessionID, string(decisionStatus), "", "LIVENESS_FAILED")
		_ = svc.checkRepo.PurgeSession(db, params.SessionID, false)
	} else {
		_ = svc.sessionRepo.UpdateStatus(db, params.SessionID, string(sessionStatus), string(decisionStatus))
	}

	// 7. The provider's copy of the selfie is no longer needed. If this fails, the
	// clean-up tries again.
	if verdict == "live" || verdict == "failed" {
		if err := deleteProviderSession(ctx, db, svc.face, session.SessionID, session.ProviderSessionID); err != nil {
			slog.Error("[liveness] deleting the provider's session failed", "error", err.Error())
		}
	}

	// 8. Audit log (best-effort).
	auditDetails, _ := json.Marshal(map[string]any{
		"verdict":        verdict,
		"confidence":     confidence,
		"providerStatus": result.ProviderStatus,
	})
	_ = svc.auditRepo.Create(db, &models.AuditLog{
		UserID:    params.UserID,
		Action:    "liveness_result_fetched",
		SessionID: params.SessionID,
		Details:   auditDetails,
	})

	return &GetLivenessResultOutput{
		SessionID:          params.SessionID,
		Complete:           true,
		Passed:             verdict == "live",
		LivenessStatus:     result.ProviderStatus,
		LivenessConfidence: confidence,
	}, nil
}
