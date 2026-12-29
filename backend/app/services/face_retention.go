package services

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"user-authentication/app/models"
	"user-authentication/app/repositories"
	"user-authentication/lib/provider"
)

// FaceTemplateRetention is how long a face template is kept after the user's last
// sign-in or verification, as the consent notice promises. Renewing a session without
// signing in again doesn't count.
const FaceTemplateRetention = 365 * 24 * time.Hour

// FaceCleanup is what PurgeFaceTemplates deleted.
type FaceCleanup struct {
	Inactive int // templates of users with no interaction for FaceTemplateRetention
	Orphaned int // templates of accounts that no longer exist
}

// PurgeFaceTemplates deletes the face templates the consent notice says we no longer
// keep: those of users whose last interaction (sign-in, sign-up or verification) was
// more than FaceTemplateRetention ago, whose consent is then ended, and those of
// accounts that were deleted.
func PurgeFaceTemplates(ctx context.Context, db *gorm.DB, face provider.FaceProvider, collectionID string, now time.Time) (FaceCleanup, error) {
	var done FaceCleanup

	type held struct {
		UserID string
		FaceID string
	}
	var stale []held
	if err := db.Raw(`
		SELECT c.user_id, c.provider_face_id AS face_id
		  FROM public.biometric_consents c
		  JOIN public.users u ON u.user_id = c.user_id
		 WHERE c.provider_face_id IS NOT NULL
		   AND GREATEST(u.created_at,
		                COALESCE(u.last_login_at, u.created_at),
		                COALESCE((SELECT max(s.created_at) FROM public.verification_sessions s
		                           WHERE s.user_id = c.user_id), u.created_at)) < ?`,
		now.Add(-FaceTemplateRetention)).Scan(&stale).Error; err != nil {
		return done, err
	}
	for _, h := range stale {
		// The template goes first: if deleting it fails, the consent still names it
		// and the next run tries again.
		if err := face.DeleteFace(ctx, collectionID, h.FaceID); err != nil {
			return done, err
		}
		if err := db.Exec(`UPDATE public.biometric_consents
			SET provider_face_id = NULL, revoked_at = COALESCE(revoked_at, ?)
			WHERE user_id = ? AND provider_face_id = ?`, now, h.UserID, h.FaceID).Error; err != nil {
			return done, err
		}
		details, _ := json.Marshal(map[string]any{"reason": "inactive for 1 year"})
		_ = repositories.NewAuditRepo().Create(db, &models.AuditLog{
			UserID: h.UserID, Action: "face_template_expired", Details: details,
		})
		done.Inactive++
	}

	// A deleted account takes its consent rows with it, so the provider's own list
	// is the only record of its template.
	faces, err := face.ListFaces(ctx, collectionID)
	if err != nil {
		return done, err
	}
	if len(faces) == 0 {
		return done, nil
	}
	ids := make([]string, 0, len(faces))
	for _, f := range faces {
		if f.UserID != "" {
			ids = append(ids, f.UserID)
		}
	}
	var existing []string
	if len(ids) > 0 {
		if err := db.Raw(`SELECT user_id::text FROM public.users WHERE user_id::text IN ?`, ids).
			Scan(&existing).Error; err != nil {
			return done, err
		}
	}
	alive := make(map[string]bool, len(existing))
	for _, id := range existing {
		alive[id] = true
	}
	for _, f := range faces {
		// A template with no user is left: it can't be matched to an account.
		if f.UserID == "" || alive[f.UserID] {
			continue
		}
		if err := face.DeleteFace(ctx, collectionID, f.FaceID); err != nil {
			return done, err
		}
		done.Orphaned++
	}
	return done, nil
}

func logFaceCleanup(done FaceCleanup, err error) {
	if err != nil {
		slog.Error("[retention] face template cleanup failed", "error", err.Error())
	}
	if done.Inactive > 0 || done.Orphaned > 0 {
		slog.Info("[retention] deleted face templates", "inactive", done.Inactive, "deletedAccounts", done.Orphaned)
	}
}
