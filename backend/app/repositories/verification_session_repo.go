package repositories

import (
	"errors"
	"fmt"
	"time"

	"user-authentication/app/models"
	dbmodels "user-authentication/app/repositories/db_models"

	"gorm.io/gorm"
)

// VerificationSessionRepoInterface defines data access for verification sessions.
type VerificationSessionRepoInterface interface {
	Create(db *gorm.DB, session *models.VerificationSession) (*models.VerificationSession, error)
	GetBySessionAndUser(db *gorm.DB, sessionID, userID string) (*models.VerificationSession, error)
	UpdateStatus(db *gorm.DB, sessionID, status, decisionStatus string) error
	// CountSince counts the user's sessions started at or after since (attempt limits).
	CountSince(db *gorm.DB, userID string, since time.Time) (int64, error)
	// Finish records the outcome: the document type checked and, on failure, why.
	Finish(db *gorm.DB, sessionID, decisionStatus, documentType, failureReason string) error
}

type verificationSessionRepo struct{}

// NewVerificationSessionRepo returns the default implementation.
func NewVerificationSessionRepo() VerificationSessionRepoInterface {
	return &verificationSessionRepo{}
}

func (r *verificationSessionRepo) Create(db *gorm.DB, session *models.VerificationSession) (*models.VerificationSession, error) {
	row := toDBSession(session)
	if err := db.Create(row).Error; err != nil {
		return nil, fmt.Errorf("create verification session: %w", err)
	}
	return fromDBSession(row), nil
}

func (r *verificationSessionRepo) GetBySessionAndUser(db *gorm.DB, sessionID, userID string) (*models.VerificationSession, error) {
	var row dbmodels.VerificationSession
	err := db.Where("session_id = ? AND user_id = ?", sessionID, userID).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("session not found")
		}
		return nil, fmt.Errorf("get verification session: %w", err)
	}
	return fromDBSession(&row), nil
}

func (r *verificationSessionRepo) UpdateStatus(db *gorm.DB, sessionID, status, decisionStatus string) error {
	updates := map[string]any{}
	if status != "" {
		updates["status"] = status
	}
	if decisionStatus != "" {
		updates["decision_status"] = decisionStatus
	}
	return db.Model(&dbmodels.VerificationSession{}).
		Where("session_id = ?", sessionID).
		Updates(updates).Error
}

func (r *verificationSessionRepo) CountSince(db *gorm.DB, userID string, since time.Time) (int64, error) {
	var n int64
	err := db.Model(&dbmodels.VerificationSession{}).
		Where("user_id = ? AND created_at >= ?", userID, since).
		Count(&n).Error
	return n, err
}

func (r *verificationSessionRepo) Finish(db *gorm.DB, sessionID, decisionStatus, documentType, failureReason string) error {
	return db.Model(&dbmodels.VerificationSession{}).
		Where("session_id = ?", sessionID).
		Updates(map[string]any{
			"status":          string(models.SessionStatusCompleted),
			"decision_status": decisionStatus,
			"document_type":   nullable(documentType),
			"failure_reason":  nullable(failureReason),
		}).Error
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ── Converters ────────────────────────────────────────────────────────────────

func toDBSession(m *models.VerificationSession) *dbmodels.VerificationSession {
	return &dbmodels.VerificationSession{
		SessionID:         m.SessionID,
		UserID:            m.UserID,
		ModuleType:        m.ModuleType,
		Status:            string(m.Status),
		DecisionStatus:    string(m.DecisionStatus),
		Provider:          m.Provider,
		ProviderSessionID: m.ProviderSessionID,
		DocumentType:      nullable(m.DocumentType),
		FailureReason:     nullable(m.FailureReason),
		ConsentID:         nullable(m.ConsentID),
	}
}

func fromDBSession(row *dbmodels.VerificationSession) *models.VerificationSession {
	return &models.VerificationSession{
		SessionID:         row.SessionID,
		UserID:            row.UserID,
		ModuleType:        row.ModuleType,
		Status:            models.SessionStatus(row.Status),
		DecisionStatus:    models.DecisionStatus(row.DecisionStatus),
		Provider:          row.Provider,
		ProviderSessionID: row.ProviderSessionID,
		DocumentType:      deref(row.DocumentType),
		FailureReason:     deref(row.FailureReason),
		ConsentID:         deref(row.ConsentID),
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
}
