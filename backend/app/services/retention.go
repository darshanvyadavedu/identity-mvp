package services

import (
	"context"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"user-authentication/app/models"
	"user-authentication/lib/provider"
)

// CaptureLimit is how long anything captured may be used: a passed selfie waits this
// long for the ID, and the text read from the ID this long for the optional "save my
// details" step. After that it is refused and deleted. A session whose selfie never
// came ends this long after it started. The consent notice promises 24 hours at most.
const CaptureLimit = 15 * time.Minute

// captureGrace keeps the clean-up away from a request that came just in time and is
// still running. It is longer than the server's request timeout.
const captureGrace = time.Minute

// RetentionInterval is how often the clean-up runs while the service is awake.
// deploy/setup-retention-schedule.sh uses the same interval.
const RetentionInterval = 7 * time.Minute

// CodeSessionExpired ends a session that was not finished within CaptureLimit.
const CodeSessionExpired = "SESSION_EXPIRED"

// PurgeCaptures ends the sessions past CaptureLimit. It then deletes the images and
// raw answers of every ended session, which also covers one whose own delete failed,
// and the text read from an ID. That text stays only for a verified user, until
// CaptureLimit after the ID was read.
func PurgeCaptures(db *gorm.DB, now time.Time) error {
	before := now.Add(-CaptureLimit - captureGrace)
	var ended, cleared int64
	err := db.Transaction(func(tx *gorm.DB) error {
		// The selfie check is written once, when it is decided, so updated_at is when
		// the selfie passed.
		res := tx.Exec(`
			UPDATE public.verification_sessions s
			   SET status = ?, decision_status = ?, failure_reason = ?, updated_at = ?
			 WHERE s.status <> ? AND s.created_at < ?
			   AND NOT (s.status = ? AND EXISTS (
			       SELECT 1 FROM public.biometric_checks c
			        WHERE c.session_id = s.session_id AND c.entity_type = ? AND c.updated_at >= ?))`,
			models.SessionStatusCompleted, models.DecisionStatusFailed, CodeSessionExpired, now,
			models.SessionStatusCompleted, before,
			models.SessionStatusLivenessPassed, models.EntityTypeLiveness, before)
		if res.Error != nil {
			return res.Error
		}
		ended = res.RowsAffected
		res = tx.Exec(`
			UPDATE public.biometric_checks c
			   SET reference_image = NULL,
			       raw_response = NULL,
			       entity_value = CASE WHEN c.entity_type = @doc AND (s.decision_status IS DISTINCT FROM @verified OR c.created_at < @before)
			                           THEN NULL ELSE c.entity_value END
			  FROM public.verification_sessions s
			 WHERE s.session_id = c.session_id AND s.status = @completed
			   AND (c.reference_image IS NOT NULL
			        OR c.raw_response IS NOT NULL
			        OR (c.entity_type = @doc AND c.entity_value IS NOT NULL
			            AND (s.decision_status IS DISTINCT FROM @verified OR c.created_at < @before)))`,
			map[string]any{
				"doc": models.EntityTypeDocScan, "verified": models.DecisionStatusVerified,
				"completed": models.SessionStatusCompleted, "before": before,
			})
		cleared = res.RowsAffected
		return res.Error
	})
	if err == nil && ended+cleared > 0 {
		slog.Info("[retention] cleared captures", "sessionsEnded", ended, "checksCleared", cleared)
	}
	return err
}

// RunRetention clears captures now and then every RetentionInterval, and face
// templates now and then every hour, until ctx ends. The service may sleep between
// requests, so it also runs on every start, and Cloud Scheduler calls
// POST /internal/retention.
func RunRetention(ctx context.Context, db *gorm.DB, face provider.FaceProvider, collectionID string) {
	captures := func() {
		if err := PurgeCaptures(db, time.Now()); err != nil {
			slog.Error("[retention] purge failed", "error", err.Error())
		}
	}
	templates := func() {
		if face != nil {
			logFaceCleanup(PurgeFaceTemplates(ctx, db, face, collectionID, time.Now()))
		}
	}
	captures()
	templates()
	often, hourly := time.NewTicker(RetentionInterval), time.NewTicker(time.Hour)
	defer often.Stop()
	defer hourly.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-often.C:
			captures()
		case <-hourly.C:
			templates()
		}
	}
}
