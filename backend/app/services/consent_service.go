package services

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"user-authentication/app/models"
	"user-authentication/app/repositories"
	"user-authentication/config"
	"user-authentication/lib/provider"

	"gorm.io/gorm"
)

// StoreConsentParams holds the input for StoreConsent.
type StoreConsentParams struct {
	SessionID string
	UserID    string
	Fields    []string
}

// StoreConsentResult holds the output for StoreConsent.
type StoreConsentResult struct {
	Stored bool
}

// ConsentServiceInterface defines the contract for consent operations.
type ConsentServiceInterface interface {
	StoreConsent(ctx context.Context, db *gorm.DB, params *StoreConsentParams) (*StoreConsentResult, ServiceErrorInterface)
	// DeleteSavedDetails deletes the details from the ID the user chose to keep.
	// Their verified status stays; it holds none of these details.
	DeleteSavedDetails(db *gorm.DB, userID string) ServiceErrorInterface
	// VerificationSummary tells a user what is verified and kept about them. It names the
	// saved details, and never holds their values.
	VerificationSummary(db *gorm.DB, userID string) (*repositories.VerificationSummary, ServiceErrorInterface)
}

type consentService struct {
	sessionRepo repositories.VerificationSessionRepoInterface
	checkRepo   repositories.BiometricCheckRepoInterface
	consentRepo repositories.ConsentRepoInterface
	auditRepo   repositories.AuditRepoInterface
	face        provider.FaceProvider
}

// ConsentServiceOption configures a consentService.
type ConsentServiceOption func(*consentService)

// NewConsentService returns a new ConsentServiceInterface with default dependencies.
func NewConsentService(opts ...ConsentServiceOption) ConsentServiceInterface {
	svc := &consentService{
		sessionRepo: repositories.NewVerificationSessionRepo(),
		checkRepo:   repositories.NewBiometricCheckRepo(),
		consentRepo: repositories.NewConsentRepo(),
		auditRepo:   repositories.NewAuditRepo(),
		face:        ActiveFace(),
	}
	for _, opt := range opts {
		opt(svc)
	}
	return svc
}

func ConfigureConsentSessionRepo(r repositories.VerificationSessionRepoInterface) ConsentServiceOption {
	return func(s *consentService) { s.sessionRepo = r }
}

func ConfigureConsentCheckRepo(r repositories.BiometricCheckRepoInterface) ConsentServiceOption {
	return func(s *consentService) { s.checkRepo = r }
}

func ConfigureConsentRepo(r repositories.ConsentRepoInterface) ConsentServiceOption {
	return func(s *consentService) { s.consentRepo = r }
}

func ConfigureConsentAuditRepo(r repositories.AuditRepoInterface) ConsentServiceOption {
	return func(s *consentService) { s.auditRepo = r }
}

// storableFields are the details a user may choose to keep, encrypted. The street address and
// the document number are never stored (see the consent text).
var storableFields = map[string]bool{
	"first_name": true, "last_name": true, "dob": true, "expiry_date": true, "issuing_country": true,
}

func checkStorable(fields []string) ServiceErrorInterface {
	for _, f := range fields {
		if !storableFields[f] {
			return ErrBadRequest(fmt.Sprintf("%q can't be stored", f))
		}
	}
	return nil
}

// storeDetails keeps the chosen fields of an ID, encrypted, each with a record of the
// user's choice. All or nothing.
func storeDetails(db *gorm.DB, repo repositories.ConsentRepoInterface, userID, sessionID string, fields []string, doc *provider.DocumentData) error {
	values := map[string]string{
		"first_name":      doc.FirstName,
		"last_name":       doc.LastName,
		"dob":             doc.DOB,
		"expiry_date":     doc.Expiry,
		"issuing_country": doc.IssuingCountry,
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, field := range fields {
			if values[field] == "" {
				continue
			}
			consent, err := repo.CreateConsent(tx, &models.ConsentRecord{
				UserID: userID, SessionID: sessionID, FieldName: field, Consented: true,
			})
			if err != nil {
				return fmt.Errorf("store consent for %s: %w", field, err)
			}
			cipherB64, ivB64, err := encryptAESGCM(values[field], config.Get().EncryptionKey)
			if err != nil {
				return fmt.Errorf("encrypt %s: %w", field, err)
			}
			if _, err := repo.CreateVerifiedData(tx, &models.VerifiedData{
				UserID: userID, SessionID: sessionID, ConsentID: consent.ConsentID,
				FieldName: field, EncryptedValue: cipherB64, EncryptionIV: ivB64,
			}); err != nil {
				return fmt.Errorf("store verified data for %s: %w", field, err)
			}
		}
		return nil
	})
}

func (svc *consentService) StoreConsent(ctx context.Context, db *gorm.DB, params *StoreConsentParams) (*StoreConsentResult, ServiceErrorInterface) {
	// 1. Load and validate session.
	session, err := svc.sessionRepo.GetBySessionAndUser(db, params.SessionID, params.UserID)
	if err != nil {
		return nil, ErrNotFound("session not found")
	}
	if session.DecisionStatus != models.DecisionStatusVerified {
		return nil, ErrBadRequest(fmt.Sprintf("session is not verified (current: %s)", session.DecisionStatus))
	}
	if err := checkStorable(params.Fields); err != nil {
		return nil, err
	}

	// 2. The text read from the ID, kept only for CaptureLimit for this step.
	docCheck, err := svc.checkRepo.GetLatestBySessionAndType(db, params.SessionID, models.EntityTypeDocScan)
	if err != nil {
		return nil, ErrInternalServer("doc scan check not found")
	}
	if len(docCheck.EntityValue) > 0 && time.Since(docCheck.CreatedAt) > CaptureLimit {
		if err := svc.checkRepo.PurgeSession(db, params.SessionID, false); err != nil {
			slog.Error("[consent] deleting expired details failed", "error", err.Error())
		}
		docCheck.EntityValue = nil
	}
	if len(docCheck.EntityValue) == 0 {
		return nil, ErrCoded("DETAILS_EXPIRED", "These details are no longer available.", http.StatusGone)
	}
	var extracted provider.DocumentData
	_ = json.Unmarshal(docCheck.EntityValue, &extracted)

	// 3. Store consent_records + encrypted verified_data.
	if err := storeDetails(db, svc.consentRepo, params.UserID, params.SessionID, params.Fields, &extracted); err != nil {
		return nil, ErrInternalServer(err.Error())
	}

	// 4. Done with the text read from the ID.
	_ = svc.checkRepo.PurgeSession(db, params.SessionID, false)

	// 5. Audit log (best-effort).
	details, _ := json.Marshal(map[string]any{"fields": params.Fields})
	_ = svc.auditRepo.Create(db, &models.AuditLog{
		UserID:    params.UserID,
		Action:    "consent_stored",
		SessionID: params.SessionID,
		Details:   details,
	})

	return &StoreConsentResult{Stored: true}, nil
}

func (svc *consentService) DeleteSavedDetails(db *gorm.DB, userID string) ServiceErrorInterface {
	if err := svc.consentRepo.DeleteVerifiedDataByUser(db, userID); err != nil {
		return ErrInternalServer("delete saved details: " + err.Error())
	}
	_ = svc.auditRepo.Create(db, &models.AuditLog{UserID: userID, Action: "saved_details_deleted", Details: []byte("{}")})
	return nil
}

func (svc *consentService) VerificationSummary(db *gorm.DB, userID string) (*repositories.VerificationSummary, ServiceErrorInterface) {
	summary, err := repositories.GetVerificationSummary(db, userID, time.Now())
	if err != nil {
		return nil, ErrInternalServer("read verification summary: " + err.Error())
	}
	return summary, nil
}
