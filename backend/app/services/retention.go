package services

import (
	"context"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"user-authentication/app/models"
	"user-authentication/lib/provider"
)

// CaptureRetention is the longest the selfie image, ID photo results and the text
// read from the ID are kept, as the consent notice promises.
const CaptureRetention = 24 * time.Hour

// CodeSessionExpired ends a session that was left unfinished past CaptureRetention.
const CodeSessionExpired = "SESSION_EXPIRED"

// PurgeExpiredCaptures deletes what was captured in sessions that started more than
// CaptureRetention before now: the selfie image, the providers' raw answers and the
// text read from the ID. Sessions left unfinished are ended. It returns how many
// checks were cleared.
func PurgeExpiredCaptures(db *gorm.DB, now time.Time) (int64, error) {
	before := now.Add(-CaptureRetention)
	ended := db.Exec(`
		UPDATE public.verification_sessions
		   SET status = ?, decision_status = ?, failure_reason = ?, updated_at = ?
		 WHERE status <> ? AND created_at < ?`,
		models.SessionStatusCompleted, models.DecisionStatusFailed, CodeSessionExpired, now,
		models.SessionStatusCompleted, before)
	if ended.Error != nil {
		return 0, ended.Error
	}
	cleared := db.Exec(`
		UPDATE public.biometric_checks
		   SET reference_image = NULL,
		       raw_response = NULL,
		       entity_value = CASE WHEN entity_type = ? THEN NULL ELSE entity_value END
		 WHERE created_at < ?
		   AND (reference_image IS NOT NULL
		        OR raw_response IS NOT NULL
		        OR (entity_type = ? AND entity_value IS NOT NULL))`,
		models.EntityTypeDocScan, before, models.EntityTypeDocScan)
	return cleared.RowsAffected, cleared.Error
}

// RunRetention clears expired captures and face templates now and then every
// interval until ctx ends. The service may sleep between requests, so it also runs
// on every start.
func RunRetention(ctx context.Context, db *gorm.DB, face provider.FaceProvider, collectionID string, every time.Duration) {
	run := func() {
		n, err := PurgeExpiredCaptures(db, time.Now())
		if err != nil {
			slog.Error("[retention] purge failed", "error", err.Error())
		} else if n > 0 {
			slog.Info("[retention] cleared expired captures", "checks", n)
		}
		if face != nil {
			logFaceCleanup(PurgeFaceTemplates(ctx, db, face, collectionID, time.Now()))
		}
	}
	run()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}
