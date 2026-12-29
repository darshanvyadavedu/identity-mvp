package services

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"user-authentication/app/models"
	"user-authentication/lib/provider"
)

// CaptureRetention is the longest the selfie image, ID photo results and the text
// read from the ID are kept, as the consent notice promises.
const CaptureRetention = 24 * time.Hour

// SelfieTimeLimit is how long after a passed selfie the ID may be sent. Later than
// that the session ends and the selfie image is deleted.
const SelfieTimeLimit = 15 * time.Minute

// selfieGrace keeps the clean-up away from an ID that was sent just in time and is
// still being checked. It is longer than the server's request timeout.
const selfieGrace = time.Minute

// CodeSessionExpired ends a session whose ID did not come within SelfieTimeLimit, or
// that was left unfinished past CaptureRetention.
const CodeSessionExpired = "SESSION_EXPIRED"

// PurgeStaleSelfies ends the sessions whose selfie passed but whose ID did not come
// within SelfieTimeLimit. It then deletes the images and raw answers of every ended
// session, which also covers one whose own delete failed. The text read from an ID
// stays only for a verified user, for the "save my details" step. It returns how
// many sessions were ended.
func PurgeStaleSelfies(db *gorm.DB, now time.Time) (int64, error) {
	var ended int64
	err := db.Transaction(func(tx *gorm.DB) error {
		// The selfie check is written once, when it passes, so updated_at is that time.
		res := tx.Exec(`
			UPDATE public.verification_sessions s
			   SET status = ?, decision_status = ?, failure_reason = ?, updated_at = ?
			  FROM public.biometric_checks c
			 WHERE c.session_id = s.session_id AND c.entity_type = ?
			   AND s.status = ? AND c.updated_at < ?`,
			models.SessionStatusCompleted, models.DecisionStatusFailed, CodeSessionExpired, now,
			models.EntityTypeLiveness, models.SessionStatusLivenessPassed, now.Add(-SelfieTimeLimit-selfieGrace))
		if res.Error != nil {
			return res.Error
		}
		ended = res.RowsAffected
		return tx.Exec(`
			UPDATE public.biometric_checks c
			   SET reference_image = NULL,
			       raw_response = NULL,
			       entity_value = CASE WHEN c.entity_type = ? AND s.decision_status = ? THEN NULL ELSE c.entity_value END
			  FROM public.verification_sessions s
			 WHERE s.session_id = c.session_id AND s.status = ?
			   AND (c.reference_image IS NOT NULL
			        OR c.raw_response IS NOT NULL
			        OR (c.entity_type = ? AND s.decision_status = ? AND c.entity_value IS NOT NULL))`,
			models.EntityTypeDocScan, models.DecisionStatusFailed, models.SessionStatusCompleted,
			models.EntityTypeDocScan, models.DecisionStatusFailed).Error
	})
	return ended, err
}

// PurgeCaptures runs both clean-ups: selfies past SelfieTimeLimit, and anything
// captured more than CaptureRetention ago. One failing does not stop the other.
func PurgeCaptures(db *gorm.DB, now time.Time) error {
	ended, staleErr := PurgeStaleSelfies(db, now)
	cleared, expiredErr := PurgeExpiredCaptures(db, now)
	if ended > 0 || cleared > 0 {
		slog.Info("[retention] cleared captures", "staleSelfies", ended, "expiredChecks", cleared)
	}
	return errors.Join(staleErr, expiredErr)
}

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
// on every start, and Cloud Scheduler calls POST /internal/retention.
func RunRetention(ctx context.Context, db *gorm.DB, face provider.FaceProvider, collectionID string, every time.Duration) {
	run := func() {
		if err := PurgeCaptures(db, time.Now()); err != nil {
			slog.Error("[retention] purge failed", "error", err.Error())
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
