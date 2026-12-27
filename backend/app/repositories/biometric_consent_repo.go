package repositories

import (
	"errors"
	"time"

	dbmodels "user-authentication/app/repositories/db_models"

	"gorm.io/gorm"
)

// BiometricConsentRepoInterface stores the written releases users give before capture.
type BiometricConsentRepoInterface interface {
	Create(db *gorm.DB, consent *dbmodels.BiometricConsent) error
	// Active returns the user's newest consent that is not revoked, or nil.
	Active(db *gorm.DB, userID string) (*dbmodels.BiometricConsent, error)
	SetFaceID(db *gorm.DB, consentID, faceID string) error
	// Revoke marks every active consent revoked and returns the face templates to delete.
	Revoke(db *gorm.DB, userID string, at time.Time) ([]string, error)
}

type biometricConsentRepo struct{}

// NewBiometricConsentRepo returns the default implementation.
func NewBiometricConsentRepo() BiometricConsentRepoInterface { return &biometricConsentRepo{} }

func (r *biometricConsentRepo) Create(db *gorm.DB, consent *dbmodels.BiometricConsent) error {
	return db.Create(consent).Error
}

func (r *biometricConsentRepo) Active(db *gorm.DB, userID string) (*dbmodels.BiometricConsent, error) {
	var row dbmodels.BiometricConsent
	err := db.Where("user_id = ? AND revoked_at IS NULL", userID).Order("consented_at DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *biometricConsentRepo) SetFaceID(db *gorm.DB, consentID, faceID string) error {
	return db.Model(&dbmodels.BiometricConsent{}).Where("consent_id = ?", consentID).
		Update("provider_face_id", faceID).Error
}

func (r *biometricConsentRepo) Revoke(db *gorm.DB, userID string, at time.Time) ([]string, error) {
	var faceIDs []string
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&dbmodels.BiometricConsent{}).
			Where("user_id = ? AND provider_face_id IS NOT NULL", userID).
			Pluck("provider_face_id", &faceIDs).Error; err != nil {
			return err
		}
		return tx.Model(&dbmodels.BiometricConsent{}).
			Where("user_id = ? AND (revoked_at IS NULL OR provider_face_id IS NOT NULL)", userID).
			Updates(map[string]any{"revoked_at": gorm.Expr("COALESCE(revoked_at, ?)", at), "provider_face_id": nil}).Error
	})
	return faceIDs, err
}
