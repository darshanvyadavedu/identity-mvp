package repositories

import (
	dbmodels "user-authentication/app/repositories/db_models"

	"gorm.io/gorm"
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
