package repositories

import (
	"time"

	dbmodels "user-authentication/app/repositories/db_models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// EnsureUser creates the public.users row for a signed-in user if oauth-service has not
// written it yet, so foreign keys to users(user_id) hold. It never changes an existing row.
func EnsureUser(db *gorm.DB, userID, email string) error {
	if userID == "" || email == "" {
		return nil
	}
	row := dbmodels.User{UserID: userID, Email: email}
	return db.Where("user_id = ?", userID).FirstOrCreate(&row).Error
}

// IsVerified reports whether the user passed the ID check and it has not expired.
func IsVerified(db *gorm.DB, userID string, now time.Time) (bool, error) {
	var n int64
	err := db.Model(&dbmodels.User{}).
		Where("user_id = ? AND id_verified AND (id_verification_expires_at IS NULL OR id_verification_expires_at > ?)", userID, now).
		Count(&n).Error
	return n > 0, err
}

// MarkVerified records a passed ID check, valid until the document expires.
func MarkVerified(db *gorm.DB, userID string, at, expires time.Time) error {
	res := db.Model(&dbmodels.User{}).Where("user_id = ?", userID).Updates(map[string]any{
		"id_verified":                true,
		"id_verified_at":             at,
		"id_verification_expires_at": expires,
	})
	if res.Error == nil && res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return res.Error
}

// SetVerifiedClaim makes value the user's one verified claim of this type, e.g. state =
// "CA, US". Older claims of the type expire first: a person lives in one place at a time.
func SetVerifiedClaim(db *gorm.DB, userID, claimType, value string, expires time.Time) error {
	if err := db.Model(&dbmodels.UserClaim{}).
		Where("user_id = ? AND claim_type = ? AND claim_value <> ? AND status = 'verified'", userID, claimType, value).
		Updates(map[string]any{"status": "expired", "updated_at": time.Now()}).Error; err != nil {
		return err
	}
	row := dbmodels.UserClaim{UserID: userID, ClaimType: claimType, ClaimValue: value, Status: "verified", ExpiresAt: &expires}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "claim_type"}, {Name: "claim_value"}},
		DoUpdates: clause.Assignments(map[string]any{"status": "verified", "expires_at": expires, "updated_at": time.Now()}),
	}).Create(&row).Error
}
