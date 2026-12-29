package services

import (
	"context"
	"net/http"
	"testing"
	"time"

	"user-authentication/app/models"
	"user-authentication/app/repositories"
	"user-authentication/lib/provider"

	"gorm.io/gorm"
)

// livenessFace answers the liveness poll and counts how often it is asked.
type livenessFace struct {
	fakeFace
	polls int
}

func (f *livenessFace) GetLivenessResult(context.Context, string) (*provider.LivenessResult, error) {
	f.polls++
	return &provider.LivenessResult{
		Complete: true, Verdict: "live", Confidence: 90, ProviderStatus: "Succeeded",
		ReferenceImage: "data:image/jpeg;base64,/9j/AA==",
	}, nil
}

// selfieAt says the session's selfie passed at the given time.
func selfieAt(t *testing.T, db *gorm.DB, sessionID string, at time.Time) {
	t.Helper()
	if err := db.Exec(`UPDATE public.biometric_checks SET updated_at = ?, status = 'succeeded'
		WHERE session_id = ? AND entity_type = 'liveness'`, at, sessionID).Error; err != nil {
		t.Fatal(err)
	}
}

func images(db *gorm.DB, sessionID string) (n int64) {
	db.Raw(`SELECT count(reference_image) FROM public.biometric_checks WHERE session_id = ?`, sessionID).Scan(&n)
	return n
}

func sessionState(t *testing.T, db *gorm.DB, userID, sessionID string) *models.VerificationSession {
	t.Helper()
	s, err := repositories.NewVerificationSessionRepo().GetBySessionAndUser(db, sessionID, userID)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestIDIsAcceptedUpToTheTimeLimit(t *testing.T) {
	db := testDB(t)
	user, face := newUser(t, db), &fakeFace{similarity: 92}
	session := startedSession(t, db, user, face)
	selfieAt(t, db, session, testDay.Add(-SelfieTimeLimit))
	if _, err := upload(db, face, testLicense(), user, session); err != nil {
		t.Fatalf("upload at the limit: %s", err.Code())
	}
}

func TestLateIDEndsTheSessionAndDeletesTheSelfie(t *testing.T) {
	db := testDB(t)
	user, face := newUser(t, db), &fakeFace{similarity: 92}
	session := startedSession(t, db, user, face)
	selfieAt(t, db, session, testDay.Add(-SelfieTimeLimit-time.Second))

	// The second try finds the session already ended and gets the same answer.
	for range 2 {
		_, err := upload(db, face, testLicense(), user, session)
		if err == nil || err.Code() != CodeSessionExpired || err.HttpStatus() != http.StatusGone {
			t.Fatalf("late ID: %+v", err)
		}
	}
	if n := images(db, session); n != 0 {
		t.Errorf("%d selfie images left", n)
	}
	s := sessionState(t, db, user, session)
	if s.Status != models.SessionStatusCompleted || s.DecisionStatus != models.DecisionStatusFailed || s.FailureReason != CodeSessionExpired {
		t.Errorf("session = %+v", s)
	}
	if len(face.indexed) != 0 {
		t.Error("a face template was stored")
	}
}

// Asking for the result again must not store the selfie again, restart its time
// limit, or reopen a session that has ended.
func TestSelfieResultIsRecordedOnce(t *testing.T) {
	db := testDB(t)
	user, face := newUser(t, db), &livenessFace{}
	created, err := NewSessionService(ConfigureSessionFace(face)).CreateSession(context.Background(), db,
		&CreateSessionParams{UserID: user, ConsentAccepted: true, PolicyVersion: CurrentPolicyVersion})
	if err != nil {
		t.Fatal(err.Description())
	}
	session := created.SessionID
	svc := NewLivenessService(ConfigureLivenessFace(face))
	result := func() (*GetLivenessResultOutput, ServiceErrorInterface) {
		return svc.GetLivenessResult(context.Background(), db, &GetLivenessResultParams{SessionID: session, UserID: user})
	}

	if r, err := result(); err != nil || !r.Passed || images(db, session) != 1 {
		t.Fatalf("first result: %+v %v", r, err)
	}
	selfieAt(t, db, session, time.Now().Add(-time.Hour))
	if r, err := result(); err != nil || !r.Complete || !r.Passed || r.LivenessConfidence != 90 {
		t.Fatalf("second result: %+v %v", r, err)
	}
	if face.polls != 1 {
		t.Errorf("provider was asked %d times", face.polls)
	}

	// The time limit was not restarted, so the clean-up ends the session...
	if _, err := PurgeStaleSelfies(db, time.Now()); err != nil {
		t.Fatal(err)
	}
	// ...and asking once more does not bring it or the image back.
	if _, err := result(); err == nil || err.Code() != CodeSessionExpired {
		t.Fatalf("result after expiry: %+v", err)
	}
	if s := sessionState(t, db, user, session); images(db, session) != 0 || s.Status != models.SessionStatusCompleted {
		t.Errorf("the session or its image came back: %+v", s)
	}
}

func TestCleanUpEndsOnlyStaleSelfies(t *testing.T) {
	db := testDB(t)
	face, now := &fakeFace{}, time.Now()
	start := func(age time.Duration) (string, string) {
		user := newUser(t, db)
		session := startedSession(t, db, user, face)
		selfieAt(t, db, session, now.Add(-age))
		return user, session
	}
	staleUser, stale := start(SelfieTimeLimit + 2*time.Minute)
	// Sent just in time, so its ID may still be being checked.
	graceUser, grace := start(SelfieTimeLimit + 30*time.Second)
	_, fresh := start(time.Minute)
	// A session that ended, but whose own delete failed.
	_, leftover := start(time.Minute)
	if err := repositories.NewVerificationSessionRepo().Finish(db, leftover, "failed", "", CodeFaceMismatch); err != nil {
		t.Fatal(err)
	}

	if _, err := PurgeStaleSelfies(db, now); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]struct {
		session string
		images  int64
	}{"stale": {stale, 0}, "in grace": {grace, 1}, "fresh": {fresh, 1}, "leftover": {leftover, 0}} {
		if got := images(db, want.session); got != want.images {
			t.Errorf("%s: %d images, want %d", name, got, want.images)
		}
	}
	if s := sessionState(t, db, staleUser, stale); s.FailureReason != CodeSessionExpired {
		t.Errorf("stale session = %+v", s)
	}
	if s := sessionState(t, db, graceUser, grace); s.Status != models.SessionStatusLivenessPassed {
		t.Errorf("session in grace = %+v", s)
	}
}

// A verified user still has 24 hours to save the details from the ID.
func TestCleanUpKeepsVerifiedDetails(t *testing.T) {
	db := testDB(t)
	user, face := newUser(t, db), &fakeFace{similarity: 92}
	session := startedSession(t, db, user, face)
	if _, err := upload(db, face, testLicense(), user, session); err != nil {
		t.Fatal(err.Code())
	}
	if err := PurgeCaptures(db, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var text int64
	db.Raw(`SELECT count(entity_value) FROM public.biometric_checks WHERE session_id = ? AND entity_type = 'doc_scan'`, session).Scan(&text)
	if text != 1 {
		t.Error("the details of a verified user were deleted early")
	}
}
