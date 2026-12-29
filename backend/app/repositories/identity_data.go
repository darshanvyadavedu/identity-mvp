package repositories

import (
	"time"

	"gorm.io/gorm"
)

// FaceTemplates returns the face templates kept for a user.
func FaceTemplates(db *gorm.DB, userID string) ([]string, error) {
	var ids []string
	err := db.Raw(`SELECT DISTINCT provider_face_id FROM public.biometric_consents
		WHERE user_id = ? AND provider_face_id IS NOT NULL`, userID).Scan(&ids).Error
	return ids, err
}

// DeleteIdentityData deletes what an ID check kept about a user, who is then no longer
// verified. All or nothing. The rows that say a check ran and that consent was given and
// withdrawn stay: they hold nothing read from the ID, and count toward the daily limit.
func DeleteIdentityData(db *gorm.DB, userID string, at time.Time) error {
	return db.Transaction(func(tx *gorm.DB) error {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`UPDATE public.users SET id_verified = false, id_verified_at = NULL, id_verification_expires_at = NULL
				WHERE user_id = ?`, []any{userID}},
			{`DELETE FROM public.user_claims WHERE user_id = ? AND claim_type IN ('state', 'city')`, []any{userID}},
			{`DELETE FROM public.verified_data WHERE user_id = ?`, []any{userID}},
			{`DELETE FROM public.identity_hashes WHERE user_id = ?`, []any{userID}},
			{`UPDATE public.verification_sessions SET document_type = NULL WHERE user_id = ?`, []any{userID}},
			{`UPDATE public.biometric_checks SET entity_value = NULL, raw_response = NULL, reference_image = NULL
				WHERE user_id = ?`, []any{userID}},
			{`UPDATE public.biometric_consents SET revoked_at = COALESCE(revoked_at, ?), provider_face_id = NULL
				WHERE user_id = ?`, []any{at, userID}},
		} {
			if err := tx.Exec(q.sql, q.args...).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
