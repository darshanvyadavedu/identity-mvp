package repositories

import (
	"time"

	"gorm.io/gorm"
)

// VerificationSummary says what is verified and kept about a user, without any of the
// personal details themselves.
type VerificationSummary struct {
	Verified     bool
	VerifiedAt   *time.Time
	ExpiresAt    *time.Time
	DocumentType string
	State, City  string
	FaceTemplate bool
	SavedFields  []string `gorm:"-"`
}

// GetVerificationSummary reads it for one user. A user never verified has an empty one.
func GetVerificationSummary(db *gorm.DB, userID string, now time.Time) (*VerificationSummary, error) {
	var s VerificationSummary
	claim := `COALESCE((SELECT claim_value FROM public.user_claims c WHERE c.user_id = u.user_id AND c.claim_type = ?
		AND c.status = 'verified' AND (c.expires_at IS NULL OR c.expires_at > ?) ORDER BY c.updated_at DESC LIMIT 1), '')`
	err := db.Raw(`
		SELECT u.id_verified AND (u.id_verification_expires_at IS NULL OR u.id_verification_expires_at > ?) AS verified,
		       u.id_verified_at AS verified_at,
		       u.id_verification_expires_at AS expires_at,
		       COALESCE((SELECT document_type FROM public.verification_sessions v
		                  WHERE v.user_id = u.user_id AND v.decision_status = 'verified'
		                  ORDER BY v.created_at DESC LIMIT 1), '') AS document_type,
		       `+claim+` AS state,
		       `+claim+` AS city,
		       EXISTS (SELECT 1 FROM public.biometric_consents b
		                WHERE b.user_id = u.user_id AND b.provider_face_id IS NOT NULL) AS face_template
		  FROM public.users u WHERE u.user_id = ?`,
		now, "state", now, "city", now, userID).Scan(&s).Error
	if err != nil {
		return nil, err
	}
	err = db.Raw(`SELECT DISTINCT field_name FROM public.verified_data WHERE user_id = ? ORDER BY 1`, userID).
		Scan(&s.SavedFields).Error
	return &s, err
}
