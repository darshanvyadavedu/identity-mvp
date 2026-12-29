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

func (svc *consentService) StoreConsent(ctx context.Context, db *gorm.DB, params *StoreConsentParams) (*StoreConsentResult, ServiceErrorInterface) {
	cfg := config.Get()

	// 1. Load and validate session.
	session, err := svc.sessionRepo.GetBySessionAndUser(db, params.SessionID, params.UserID)
	if err != nil {
		return nil, ErrNotFound("session not found")
	}
	if session.DecisionStatus != models.DecisionStatusVerified {
		return nil, ErrBadRequest(fmt.Sprintf("session is not verified (current: %s)", session.DecisionStatus))
	}
	for _, f := range params.Fields {
		if !storableFields[f] {
			return nil, ErrBadRequest(fmt.Sprintf("%q can't be stored", f))
		}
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

	fieldValues := map[string]string{
		"first_name":      extracted.FirstName,
		"last_name":       extracted.LastName,
		"dob":             extracted.DOB,
		"expiry_date":     extracted.Expiry,
		"issuing_country": extracted.IssuingCountry,
	}

	// 3. Store consent_records + encrypted verified_data.
	for _, fieldName := range params.Fields {
		value := fieldValues[fieldName]
		if value == "" {
			continue
		}

		consent, err := svc.consentRepo.CreateConsent(db, &models.ConsentRecord{
			UserID:    params.UserID,
			SessionID: params.SessionID,
			FieldName: fieldName,
			Consented: true,
		})
		if err != nil {
			return nil, ErrInternalServer(fmt.Sprintf("store consent for %s: %v", fieldName, err))
		}

		cipherB64, ivB64, encErr := encryptAESGCM(value, cfg.EncryptionKey)
		if encErr != nil {
			return nil, ErrInternalServer(fmt.Sprintf("encrypt %s: %v", fieldName, encErr))
		}

		_, err = svc.consentRepo.CreateVerifiedData(db, &models.VerifiedData{
			UserID:         params.UserID,
			SessionID:      params.SessionID,
			ConsentID:      consent.ConsentID,
			FieldName:      fieldName,
			EncryptedValue: cipherB64,
			EncryptionIV:   ivB64,
		})
		if err != nil {
			return nil, ErrInternalServer(fmt.Sprintf("store verified data for %s: %v", fieldName, err))
		}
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
