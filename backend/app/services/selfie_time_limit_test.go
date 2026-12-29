package services

import (
	"context"
	"errors"
	"net/http"
	"strings"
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

func (f *livenessFace) GetLivenessResult(ctx context.Context, id string) (*provider.LivenessResult, error) {
	f.polls++
	return f.fakeFace.GetLivenessResult(ctx, id)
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
	if len(face.ended) != 1 {
		t.Errorf("selfies deleted: %v, want one", face.ended)
	}
	s := sessionState(t, db, user, session)
	if s.Status != models.SessionStatusCompleted || s.DecisionStatus != models.DecisionStatusFailed || s.FailureReason != CodeSessionExpired {
		t.Errorf("session = %+v", s)
	}
	if len(face.indexed) != 0 {
		t.Error("a face template was stored")
	}
}

// The selfie is never stored. Asking for the result again must not restart its time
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

	if r, err := result(); err != nil || !r.Passed || images(db, session) != 0 {
		t.Fatalf("first result: %+v %v", r, err)
	}
	if len(face.ended) != 0 {
		t.Error("the selfie went before the ID was checked")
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

	if err := CleanUp(context.Background(), db, face, now); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]struct {
		session string
		selfie  bool
	}{"stale": {stale, false}, "in grace": {grace, true}, "fresh": {fresh, true}, "leftover": {leftover, false}} {
		var held bool
		db.Raw(`SELECT provider_session_id IS NOT NULL FROM public.verification_sessions WHERE session_id = ?`, want.session).Scan(&held)
		if held != want.selfie {
			t.Errorf("%s: selfie held %v, want %v", name, held, want.selfie)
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

// The provider's selfie goes when the ID is decided; when that delete failed, on the next
// clean-up; and for a user who left, when the session ends. A running session is left alone.
func TestCleanUpDeletesProviderSessions(t *testing.T) {
	db := testDB(t)
	ctx, face := context.Background(), &fakeFace{similarity: 40}
	start := func() (user, session, provider string) {
		user = newUser(t, db)
		session = startedSession(t, db, user, face)
		return user, session, sessionState(t, db, user, session).ProviderSessionID
	}
	user, session, failed := start()
	_, leftSession, left := start()
	_, _, running := start()
	selfieAt(t, db, leftSession, time.Now().Add(-time.Hour))

	// The user's answer doesn't depend on the delete.
	face.endErr = errors.New("azure is down")
	if _, err := upload(db, face, testLicense(), user, session); err == nil || err.Code() != CodeFaceMismatch {
		t.Fatalf("answer while the delete fails: %+v", err)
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
	if times[failed] != 1 || times[left] != 1 || times[running] != 0 {
		t.Errorf("deleted: failed %d, left %d, running %d; want 1, 1, 0", times[failed], times[left], times[running])
	}
}

// A selfie the provider no longer has means starting again. When the provider is only
// down, the session and the selfie stay for another try.
func TestSelfieMissingAtTheProvider(t *testing.T) {
	db := testDB(t)
	user, face := newUser(t, db), &fakeFace{similarity: 92, selfieErr: errors.New("azure is down")}
	session := startedSession(t, db, user, face)
	if _, err := upload(db, face, testLicense(), user, session); err == nil || err.HttpStatus() != http.StatusBadGateway {
		t.Fatalf("provider down: %+v", err)
	}
	if s := sessionState(t, db, user, session); s.Status != models.SessionStatusLivenessPassed || len(face.ended) != 0 {
		t.Errorf("provider down ended the session: %+v", s)
	}
	face.selfieErr = provider.ErrSessionGone
	if _, err := upload(db, face, testLicense(), user, session); err == nil || err.Code() != CodeSessionExpired {
		t.Fatalf("selfie gone: %+v", err)
	}
}

// An app that asks first never has the ID's text stored, only the chosen details.
func TestDetailsChosenBeforeTheID(t *testing.T) {
	db := testDB(t)
	cfg := config.Get()
	secret, key := cfg.HMACSecret, cfg.EncryptionKey
	cfg.HMACSecret, cfg.EncryptionKey = "test", strings.Repeat("ab", 32)
	t.Cleanup(func() { cfg.HMACSecret, cfg.EncryptionKey = secret, key })
	for _, tc := range []struct {
		fields []string
		saved  int64
	}{{[]string{}, 0}, {[]string{"first_name", "dob"}, 2}} {
		user, face := newUser(t, db), &fakeFace{similarity: 92}
		session := startedSession(t, db, user, face)
		svc := NewDocumentService(ConfigureDocProviders(fakeDoc{testLicense()}, face), ConfigureDocClock(func() time.Time { return testDay }))
		res, err := svc.UploadDocument(context.Background(), db,
			&UploadDocumentParams{SessionID: session, UserID: user, DocBytes: []byte("jpeg"), Details: &tc.fields})
		if err != nil {
			t.Fatal(err.Description())
		}
		var text, saved, plain int64
		db.Raw(`SELECT count(entity_value) FROM public.biometric_checks WHERE session_id = ? AND entity_type = 'doc_scan'`, session).Scan(&text)
		db.Raw(`SELECT count(*), count(*) FILTER (WHERE encrypted_value IN ('Ann', '1990-04-02')) FROM public.verified_data WHERE user_id = ?`, user).Row().Scan(&saved, &plain)
		if text != 0 || saved != tc.saved || plain != 0 || res.DetailsSaved != (tc.saved > 0) {
			t.Errorf("%v: ID text %d, saved %d, unencrypted %d, reported %v", tc.fields, text, saved, plain, res.DetailsSaved)
		}
	}
	// Refused before anything is read.
	_, err := NewDocumentService(ConfigureDocProviders(nil, nil)).UploadDocument(context.Background(), db,
		&UploadDocumentParams{Details: &[]string{"address"}})
	if err == nil || err.HttpStatus() != http.StatusBadRequest {
		t.Errorf("address: %+v", err)
	}
}
