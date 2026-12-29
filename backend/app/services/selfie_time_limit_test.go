package services

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"user-authentication/app/models"
	"user-authentication/app/repositories"
	"user-authentication/config"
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
	if err := db.Exec(`UPDATE public.verification_sessions SET created_at = ? WHERE session_id = ?`,
		at.Add(-10*time.Minute), sessionID).Error; err != nil {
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
	selfieAt(t, db, session, testDay.Add(-CaptureLimit))
	if _, err := upload(db, face, testLicense(), user, session); err != nil {
		t.Fatalf("upload at the limit: %s", err.Code())
	}
}

func TestLateIDEndsTheSessionAndDeletesTheSelfie(t *testing.T) {
	db := testDB(t)
	user, face := newUser(t, db), &fakeFace{similarity: 92}
	session := startedSession(t, db, user, face)
	selfieAt(t, db, session, testDay.Add(-CaptureLimit-time.Second))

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
	if len(face.ended) != 1 || face.ended[0] != created.ProviderSessionID {
		t.Errorf("provider sessions deleted: %v, want %s", face.ended, created.ProviderSessionID)
	}
	selfieAt(t, db, session, time.Now().Add(-time.Hour))
	if r, err := result(); err != nil || !r.Complete || !r.Passed || r.LivenessConfidence != 90 {
		t.Fatalf("second result: %+v %v", r, err)
	}
	if face.polls != 1 {
		t.Errorf("provider was asked %d times", face.polls)
	}

	// The time limit was not restarted, so the clean-up ends the session...
	if err := PurgeCaptures(db, time.Now()); err != nil {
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
	staleUser, stale := start(CaptureLimit + 2*time.Minute)
	// Sent just in time, so its ID may still be being checked.
	graceUser, grace := start(CaptureLimit + 30*time.Second)
	_, fresh := start(time.Minute)
	// A session that ended, but whose own delete failed.
	_, leftover := start(time.Minute)
	if err := repositories.NewVerificationSessionRepo().Finish(db, leftover, "failed", "", CodeFaceMismatch); err != nil {
		t.Fatal(err)
	}

	if err := PurgeCaptures(db, now); err != nil {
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

// The text read from the ID can be saved for CaptureLimit after verifying, then it goes.
func TestDetailsCanBeSavedForALimitedTime(t *testing.T) {
	db := testDB(t)
	// Without a secret every ID has the same blind index, and counts as a duplicate.
	secret := config.Get().HMACSecret
	config.Get().HMACSecret = "test"
	t.Cleanup(func() { config.Get().HMACSecret = secret })
	verified := func(age time.Duration) (string, string) {
		user, face := newUser(t, db), &fakeFace{similarity: 92}
		session := startedSession(t, db, user, face)
		if _, err := upload(db, face, testLicense(), user, session); err != nil {
			t.Fatal(err.Code())
		}
		if err := db.Exec(`UPDATE public.biometric_checks SET created_at = ? WHERE session_id = ?`,
			time.Now().Add(-age), session).Error; err != nil {
			t.Fatal(err)
		}
		return user, session
	}
	text := func(session string) (n int64) {
		db.Raw(`SELECT count(entity_value) FROM public.biometric_checks WHERE session_id = ? AND entity_type = 'doc_scan'`, session).Scan(&n)
		return n
	}
	_, recent := verified(CaptureLimit - time.Minute)
	_, old := verified(CaptureLimit + 2*time.Minute)
	if err := PurgeCaptures(db, time.Now()); err != nil {
		t.Fatal(err)
	}
	if text(recent) != 1 || text(old) != 0 {
		t.Errorf("after the clean-up: recent %d, old %d", text(recent), text(old))
	}

	// Too late is refused even before the clean-up has run.
	user, late := verified(CaptureLimit + time.Second)
	_, err := NewConsentService().StoreConsent(context.Background(), db,
		&StoreConsentParams{SessionID: late, UserID: user, Fields: []string{"dob"}})
	if err == nil || err.Code() != "DETAILS_EXPIRED" || text(late) != 0 {
		t.Errorf("late save: %+v, %d left", err, text(late))
	}
}

// A session left open can't be used to capture a selfie later.
func TestOldSessionTakesNoSelfie(t *testing.T) {
	db := testDB(t)
	user, face := newUser(t, db), &livenessFace{}
	created, err := NewSessionService(ConfigureSessionFace(face)).CreateSession(context.Background(), db,
		&CreateSessionParams{UserID: user, ConsentAccepted: true, PolicyVersion: CurrentPolicyVersion})
	if err != nil {
		t.Fatal(err.Description())
	}
	db.Exec(`UPDATE public.verification_sessions SET created_at = ? WHERE session_id = ?`,
		time.Now().Add(-CaptureLimit-2*time.Minute), created.SessionID)
	_, err = NewLivenessService(ConfigureLivenessFace(face)).GetLivenessResult(context.Background(), db,
		&GetLivenessResultParams{SessionID: created.SessionID, UserID: user})
	if err == nil || err.Code() != CodeSessionExpired || face.polls != 0 || images(db, created.SessionID) != 0 {
		t.Errorf("old session: %+v, asked %d times", err, face.polls)
	}
}

// The provider's copy of a selfie goes too: when a delete failed, on the next clean-up,
// and for a user who left, when the session ends. A running session is left alone.
func TestCleanUpDeletesProviderSessions(t *testing.T) {
	db := testDB(t)
	ctx, face := context.Background(), &livenessFace{}
	start := func() (user string, s *CreateSessionResult) {
		user = newUser(t, db)
		s, err := NewSessionService(ConfigureSessionFace(face)).CreateSession(ctx, db,
			&CreateSessionParams{UserID: user, ConsentAccepted: true, PolicyVersion: CurrentPolicyVersion})
		if err != nil {
			t.Fatal(err.Description())
		}
		return user, s
	}
	user, failed := start()
	_, left := start()
	_, running := start()
	db.Exec(`UPDATE public.verification_sessions SET created_at = ? WHERE session_id = ?`, time.Now().Add(-time.Hour), left.SessionID)

	// The user's result doesn't depend on the delete.
	face.endErr = errors.New("azure is down")
	r, err := NewLivenessService(ConfigureLivenessFace(face)).GetLivenessResult(ctx, db,
		&GetLivenessResultParams{SessionID: failed.SessionID, UserID: user})
	if err != nil || !r.Passed {
		t.Fatalf("result while the delete fails: %+v %v", r, err)
	}
	if err := CleanUp(ctx, db, face, time.Now()); err == nil {
		t.Error("the clean-up hid that the provider failed")
	}

	face.endErr = nil
	for range 2 { // the second run has nothing left to delete
		if err := CleanUp(ctx, db, face, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	times := map[string]int{}
	for _, id := range face.ended {
		times[id]++
	}
	if times[failed.ProviderSessionID] != 1 || times[left.ProviderSessionID] != 1 || times[running.ProviderSessionID] != 0 {
		t.Errorf("deleted: failed %d, left %d, running %d; want 1, 1, 0",
			times[failed.ProviderSessionID], times[left.ProviderSessionID], times[running.ProviderSessionID])
	}
	// The selfie is still here to be matched with the ID.
	if images(db, failed.SessionID) != 1 {
		t.Error("our copy went too early")
	}
}
