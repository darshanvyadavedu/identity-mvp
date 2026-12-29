package services

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"user-authentication/app/models"
	"user-authentication/app/repositories"
	"user-authentication/config"
	"user-authentication/lib/provider"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// These tests run the verification flow against a Postgres that has the officials-infra
// migrations applied (0001–0008). Set IDENTITY_TEST_DATABASE_URL to run them, e.g.
// postgres://localhost:5432/idv_mig_test?sslmode=disable
func testDB(t *testing.T) *gorm.DB {
	dsn := os.Getenv("IDENTITY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("IDENTITY_TEST_DATABASE_URL is not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func newUser(t *testing.T, db *gorm.DB) string {
	id := uuid.NewString()
	if err := repositories.EnsureUser(db, id, id+"@example.com"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec("DELETE FROM public.users WHERE user_id = ?", id) })
	return id
}

type fakeFace struct {
	provider.FaceProvider
	similarity float64
	found      *provider.SearchFacesResult
	indexed    []string
	deleted    []string
	stored     []provider.StoredFace
	ended      []string // provider sessions deleted
	deleteErr  error
	endErr     error
	selfieErr  error
}

func (f *fakeFace) ListFaces(context.Context, string) ([]provider.StoredFace, error) {
	return f.stored, nil
}

func (f *fakeFace) CreateLivenessSession(context.Context, string) (*provider.CreateSessionResult, error) {
	return &provider.CreateSessionResult{ProviderSessionID: "prov-" + uuid.NewString(), AuthToken: "tok"}, nil
}

func (f *fakeFace) DeleteLivenessSession(_ context.Context, id string) error {
	if f.endErr == nil {
		f.ended = append(f.ended, id)
	}
	return f.endErr
}

func (f *fakeFace) GetLivenessResult(context.Context, string) (*provider.LivenessResult, error) {
	if f.selfieErr != nil {
		return nil, f.selfieErr
	}
	return &provider.LivenessResult{
		Complete: true, Verdict: "live", Confidence: 90, ProviderStatus: "Succeeded",
		ReferenceImage: "data:image/jpeg;base64,/9j/AA==",
	}, nil
}

func (f *fakeFace) CompareFaces(context.Context, []byte, []byte) (*provider.CompareFacesResult, error) {
	return &provider.CompareFacesResult{Similarity: f.similarity, Threshold: 70, Passed: f.similarity >= 70}, nil
}

func (f *fakeFace) SearchFacesByImage(context.Context, []byte, string) (*provider.SearchFacesResult, error) {
	if f.found != nil {
		return f.found, nil
	}
	return &provider.SearchFacesResult{}, nil
}

func (f *fakeFace) IndexFace(_ context.Context, _ []byte, _, userID string) (string, error) {
	f.indexed = append(f.indexed, userID)
	return "face-" + userID, nil
}

func (f *fakeFace) DeleteFace(_ context.Context, _, faceID string) error {
	if f.deleteErr == nil {
		f.deleted = append(f.deleted, faceID)
	}
	return f.deleteErr
}

type fakeDoc struct{ data provider.DocumentData }

func (d fakeDoc) AnalyzeID(context.Context, []byte) (*provider.DocumentData, []byte, error) {
	data := d.data
	return &data, []byte(`{"raw":"never stored"}`), nil
}

var testDay = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

// startedSession creates a consented session whose liveness check passed, as the app would.
func startedSession(t *testing.T, db *gorm.DB, userID string, face *fakeFace) string {
	t.Helper()
	svc := NewSessionService(ConfigureSessionFace(face), ConfigureSessionClock(func() time.Time { return testDay }))
	res, err := svc.CreateSession(context.Background(), db, &CreateSessionParams{
		UserID: userID, ConsentAccepted: true, PolicyVersion: CurrentPolicyVersion, ClientIP: "203.0.113.9",
	})
	if err != nil {
		t.Fatalf("create session: %s", err.Description())
	}
	check, gerr := repositories.NewBiometricCheckRepo().GetBySessionAndType(db, res.SessionID, models.EntityTypeLiveness)
	if gerr != nil {
		t.Fatal(gerr)
	}
	if err := repositories.NewBiometricCheckRepo().UpdateEntityValue(db, check.CheckID, []byte(`{}`), nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := repositories.NewVerificationSessionRepo().UpdateStatus(db, res.SessionID, string(models.SessionStatusLivenessPassed), ""); err != nil {
		t.Fatal(err)
	}
	return res.SessionID
}

func upload(db *gorm.DB, face *fakeFace, doc provider.DocumentData, userID, sessionID string) (*UploadDocumentResult, ServiceErrorInterface) {
	svc := NewDocumentService(ConfigureDocProviders(fakeDoc{doc}, face), ConfigureDocClock(func() time.Time { return testDay }))
	return svc.UploadDocument(context.Background(), db, &UploadDocumentParams{SessionID: sessionID, UserID: userID, DocBytes: []byte("jpeg")})
}

func testLicense() provider.DocumentData {
	return provider.DocumentData{
		DocumentType: "idDocument.driverLicense", IssuingCountry: "USA", Region: "CA",
		IDNumber: "D" + uuid.NewString()[:7], DOB: "1990-04-02", Expiry: "2030-04-02",
		FirstName: "Ann", LastName: "Lee", Address: "123 Main St", City: "TRACY", State: "CA", PostalCode: "95376",
	}
}

func TestVerificationPasses(t *testing.T) {
	db := testDB(t)
	user := newUser(t, db)
	face := &fakeFace{similarity: 92}
	session := startedSession(t, db, user, face)

	res, err := upload(db, face, testLicense(), user, session)
	if err != nil {
		t.Fatalf("upload: %s %s", err.Code(), err.Description())
	}
	if res.DecisionStatus != "verified" || res.StateClaim != "CA, US" || res.CityClaim != "Tracy, CA, US" || res.ExpiresOn != "2030-04-02" {
		t.Fatalf("result = %+v", res)
	}

	var u struct {
		IDVerified bool
		Expires    time.Time
	}
	db.Raw("SELECT id_verified, id_verification_expires_at AS expires FROM public.users WHERE user_id = ?", user).Scan(&u)
	if !u.IDVerified || u.Expires.Format("2006-01-02") != "2030-04-02" {
		t.Fatalf("user = %+v", u)
	}
	var claims []string
	db.Raw("SELECT claim_type || '=' || claim_value FROM public.user_claims WHERE user_id = ? AND status = 'verified' ORDER BY 1", user).Scan(&claims)
	if len(claims) != 2 || claims[0] != "city=Tracy, CA, US" || claims[1] != "state=CA, US" {
		t.Fatalf("claims = %v", claims)
	}
	var images, raws int64
	db.Raw("SELECT count(*) FROM public.biometric_checks WHERE session_id = ? AND reference_image IS NOT NULL", session).Scan(&images)
	db.Raw("SELECT count(*) FROM public.biometric_checks WHERE session_id = ? AND raw_response IS NOT NULL", session).Scan(&raws)
	if images != 0 || raws != 0 {
		t.Fatalf("kept %d images and %d raw answers after the decision", images, raws)
	}
	if len(face.ended) != 1 || sessionState(t, db, user, session).ProviderSessionID != "" {
		t.Fatalf("the provider's selfie was not deleted: %v", face.ended)
	}
	var faceID *string
	db.Raw("SELECT provider_face_id FROM public.biometric_consents WHERE user_id = ?", user).Scan(&faceID)
	if faceID == nil || *faceID != "face-"+user {
		t.Fatalf("face template not linked to the consent: %v", faceID)
	}
	ok, _ := repositories.IsVerified(db, user, testDay)
	if !ok {
		t.Fatal("IsVerified = false")
	}
	if ok, _ := repositories.IsVerified(db, user, time.Date(2030, 4, 3, 0, 0, 0, 0, time.UTC)); ok {
		t.Fatal("still verified after the ID expired")
	}

	// A second session is refused: the user is verified.
	svc := NewSessionService(ConfigureSessionFace(face), ConfigureSessionClock(func() time.Time { return testDay }))
	if _, err := svc.CreateSession(context.Background(), db, &CreateSessionParams{
		UserID: user, ConsentAccepted: true, PolicyVersion: CurrentPolicyVersion,
	}); err == nil || err.Code() != CodeAlreadyVerified {
		t.Fatalf("second session: %v", err)
	}

	// Withdrawing consent deletes the face template.
	if err := svc.RevokeConsent(context.Background(), db, user); err != nil {
		t.Fatal(err.Description())
	}
	if len(face.deleted) != 1 || face.deleted[0] != "face-"+user {
		t.Fatalf("deleted = %v", face.deleted)
	}
}

func TestVerificationFailures(t *testing.T) {
	db := testDB(t)
	tests := []struct {
		name       string
		change     func(*provider.DocumentData)
		similarity float64
		code       string
		status     int
	}{
		{"expired", func(d *provider.DocumentData) { d.Expiry = "2026-01-01" }, 92, CodeDocExpired, http.StatusUnprocessableEntity},
		{"under 18", func(d *provider.DocumentData) { d.DOB = "2010-01-01" }, 92, CodeUnder18, http.StatusUnprocessableEntity},
		{"residence permit", func(d *provider.DocumentData) { d.DocumentType = "idDocument.residencePermit" }, 92, CodeDocUnsupported, http.StatusUnprocessableEntity},
		{"other face", func(*provider.DocumentData) {}, 40, CodeFaceMismatch, http.StatusUnprocessableEntity},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			user := newUser(t, db)
			face := &fakeFace{similarity: tc.similarity}
			session := startedSession(t, db, user, face)
			doc := testLicense()
			tc.change(&doc)
			_, err := upload(db, face, doc, user, session)
			if err == nil || err.Code() != tc.code || err.HttpStatus() != tc.status {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
			var row struct {
				DecisionStatus string
				FailureReason  string
			}
			db.Raw("SELECT decision_status, failure_reason FROM public.verification_sessions WHERE session_id = ?", session).Scan(&row)
			if row.DecisionStatus != "failed" || row.FailureReason != tc.code {
				t.Fatalf("session = %+v", row)
			}
			var kept int64
			db.Raw(`SELECT count(*) FROM public.biometric_checks WHERE session_id = ?
				AND (reference_image IS NOT NULL OR raw_response IS NOT NULL OR (entity_type = 'doc_scan' AND entity_value IS NOT NULL))`, session).Scan(&kept)
			if kept != 0 || len(face.ended) != 1 {
				t.Fatalf("kept captured data after a failure: %d here, deleted at the provider: %v", kept, face.ended)
			}
			if ok, _ := repositories.IsVerified(db, user, testDay); ok {
				t.Fatal("verified after a failure")
			}
			if len(face.indexed) != 0 {
				t.Fatal("enrolled a face after a failure")
			}
		})
	}
}

// A listed tester verifies with a license from outside the US; nobody else does.
func TestNonUSLicenseTesters(t *testing.T) {
	db := testDB(t)
	tester, other := newUser(t, db), newUser(t, db)
	saved := config.Get().NonUSLicenseTesters
	config.Get().NonUSLicenseTesters = map[string]bool{tester: true}
	t.Cleanup(func() { config.Get().NonUSLicenseTesters = saved })
	indian := func() provider.DocumentData {
		doc := testLicense()
		doc.IssuingCountry, doc.Region, doc.State, doc.City, doc.PostalCode = "IND", "MP", "", "", ""
		doc.Address = "Housing Board\nDHAR, MP"
		return doc
	}
	face := &fakeFace{similarity: 92}

	res, err := upload(db, face, indian(), tester, startedSession(t, db, tester, face))
	if err != nil {
		t.Fatalf("tester: %s %s", err.Code(), err.Description())
	}
	if res.DecisionStatus != "verified" || res.StateClaim != "" || res.CityClaim != "" {
		t.Fatalf("tester: %+v, want verified without a location", res)
	}
	_, err = upload(db, face, indian(), other, startedSession(t, db, other, face))
	if err == nil || err.Code() != CodeDocUnsupported {
		t.Fatalf("other user: got %v, want %s", err, CodeDocUnsupported)
	}
}

func TestSameIDOnTwoAccounts(t *testing.T) {
	db := testDB(t)
	doc := testLicense()

	first := newUser(t, db)
	face := &fakeFace{similarity: 92}
	if _, err := upload(db, face, doc, first, startedSession(t, db, first, face)); err != nil {
		t.Fatalf("first: %s", err.Description())
	}
	second := newUser(t, db)
	_, err := upload(db, face, doc, second, startedSession(t, db, second, face))
	if err == nil || err.Code() != CodeDuplicateIdentity || err.HttpStatus() != http.StatusConflict {
		t.Fatalf("second: %v", err)
	}
}

func TestSameFaceOnTwoAccounts(t *testing.T) {
	db := testDB(t)
	other := newUser(t, db)
	user := newUser(t, db)
	face := &fakeFace{similarity: 92, found: &provider.SearchFacesResult{Found: true, FaceID: "f", MatchedUserID: other}}
	_, err := upload(db, face, testLicense(), user, startedSession(t, db, user, face))
	if err == nil || err.Code() != CodeDuplicateIdentity {
		t.Fatalf("got %v", err)
	}
}

func TestAttemptLimit(t *testing.T) {
	db := testDB(t)
	user := newUser(t, db)
	face := &fakeFace{}
	for i := 0; i < MaxAttemptsPerDay; i++ {
		startedSession(t, db, user, face)
	}
	svc := NewSessionService(ConfigureSessionFace(face), ConfigureSessionClock(time.Now))
	_, err := svc.CreateSession(context.Background(), db, &CreateSessionParams{
		UserID: user, ConsentAccepted: true, PolicyVersion: CurrentPolicyVersion,
	})
	if err == nil || err.Code() != CodeTooManyAttempts {
		t.Fatalf("got %v", err)
	}
	var consents int64
	db.Raw("SELECT count(*) FROM public.biometric_consents WHERE user_id = ?", user).Scan(&consents)
	if consents != MaxAttemptsPerDay {
		t.Fatalf("consents = %d, want one per session", consents)
	}
}

func TestUnreadablePhotoCanBeRetaken(t *testing.T) {
	db := testDB(t)
	user := newUser(t, db)
	face := &fakeFace{similarity: 92}
	session := startedSession(t, db, user, face)
	blurry := testLicense()
	blurry.IDNumber = ""
	for photo := 1; photo < MaxDocPhotosPerSession; photo++ {
		_, err := upload(db, face, blurry, user, session)
		if err == nil || err.Code() != CodeDocRetake {
			t.Fatalf("photo %d: got %v, want %s", photo, err, CodeDocRetake)
		}
	}
	// The selfie is still there, so a readable photo verifies without a new session.
	if _, err := upload(db, face, testLicense(), user, session); err != nil {
		t.Fatalf("readable photo after retakes: %v", err)
	}
	if ok, _ := repositories.IsVerified(db, user, testDay); !ok {
		t.Fatal("not verified")
	}
}

func TestLastUnreadablePhotoEndsTheSession(t *testing.T) {
	db := testDB(t)
	user := newUser(t, db)
	face := &fakeFace{similarity: 92}
	session := startedSession(t, db, user, face)
	blurry := testLicense()
	blurry.Expiry = "soon"
	var err ServiceErrorInterface
	for photo := 1; photo <= MaxDocPhotosPerSession; photo++ {
		_, err = upload(db, face, blurry, user, session)
	}
	if err == nil || err.Code() != CodeDocUnreadable {
		t.Fatalf("got %v, want %s", err, CodeDocUnreadable)
	}
	var kept int64
	db.Raw(`SELECT count(*) FROM public.biometric_checks WHERE session_id = ? AND reference_image IS NOT NULL`, session).Scan(&kept)
	if kept != 0 {
		t.Fatal("kept the selfie after the session ended")
	}
}

func TestNoAttemptLimitWhenSetToZero(t *testing.T) {
	db := testDB(t)
	user := newUser(t, db)
	face := &fakeFace{}
	saved := config.Get().AttemptsPerDay
	config.Get().AttemptsPerDay = 0
	t.Cleanup(func() { config.Get().AttemptsPerDay = saved })
	for i := 0; i < MaxAttemptsPerDay+1; i++ {
		startedSession(t, db, user, face)
	}
}

// Captures go after CaptureLimit, finished or not; newer sessions are left alone.
func TestCapturesAreDeletedAfterTheLimit(t *testing.T) {
	db := testDB(t)
	userID := newUser(t, db)
	now := time.Now()
	session := func(age time.Duration, status string) string {
		var id string
		if err := db.Raw(`INSERT INTO public.verification_sessions (user_id, status, created_at)
			VALUES (?, ?, ?) RETURNING session_id`, userID, status, now.Add(-age)).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		for _, entity := range []string{"liveness", "doc_scan"} {
			if err := db.Exec(`INSERT INTO public.biometric_checks
				(session_id, user_id, entity_type, entity_value, reference_image, raw_response, created_at, updated_at)
				VALUES (?, ?, ?, '{"a":1}', 'data:image/jpeg;base64,AA==', '{"b":2}', ?, ?)`,
				id, userID, entity, now.Add(-age), now.Add(-age)).Error; err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	abandoned := session(17*time.Minute, "liveness_passed")
	finished := session(20*time.Minute, "completed")
	recent := session(10*time.Minute, "liveness_passed")

	if err := PurgeCaptures(db, now); err != nil {
		t.Fatal(err)
	}

	type left struct {
		Images, Raw, DocText int
	}
	count := func(sessionID string) left {
		var l left
		db.Raw(`SELECT count(reference_image) AS images, count(raw_response) AS raw,
			count(*) FILTER (WHERE entity_type = 'doc_scan' AND entity_value IS NOT NULL) AS doc_text
			FROM public.biometric_checks WHERE session_id = ?`, sessionID).Scan(&l)
		return l
	}
	for _, id := range []string{abandoned, finished} {
		if got := count(id); got != (left{}) {
			t.Errorf("session %s still holds %+v", id, got)
		}
	}
	if got := count(recent); got != (left{2, 2, 1}) {
		t.Errorf("a recent session lost its captures: %+v", got)
	}
	var status, reason string
	db.Raw(`SELECT status, coalesce(failure_reason, '') FROM public.verification_sessions WHERE session_id = ?`,
		abandoned).Row().Scan(&status, &reason)
	if status != "completed" || reason != CodeSessionExpired {
		t.Errorf("abandoned session is %q/%q, want completed/%s", status, reason, CodeSessionExpired)
	}
	// The liveness result itself (not an image) is kept.
	var verdicts int64
	db.Raw(`SELECT count(*) FROM public.biometric_checks WHERE session_id = ? AND entity_type = 'liveness'
		AND entity_value IS NOT NULL`, finished).Scan(&verdicts)
	if verdicts != 1 {
		t.Errorf("liveness verdict was removed")
	}
}

// Saved details can be deleted on request; another user's stay.
func TestSavedDetailsCanBeDeleted(t *testing.T) {
	db := testDB(t)
	me, other := newUser(t, db), newUser(t, db)
	for _, u := range []string{me, other} {
		if err := db.Exec(`INSERT INTO public.verified_data (user_id, field_name, encrypted_value)
			VALUES (?, 'name', 'x'), (?, 'dob', 'y')`, u, u).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := NewConsentService().DeleteSavedDetails(db, me); err != nil {
		t.Fatal(err.Description())
	}
	count := func(u string) (n int64) {
		db.Raw(`SELECT count(*) FROM public.verified_data WHERE user_id = ?`, u).Scan(&n)
		return n
	}
	if count(me) != 0 || count(other) != 2 {
		t.Errorf("left %d of mine and %d of the other user's", count(me), count(other))
	}
	var audits int64
	db.Raw(`SELECT count(*) FROM public.audit_logs WHERE user_id = ? AND action = 'saved_details_deleted'`, me).Scan(&audits)
	if audits != 1 {
		t.Errorf("deletion was not audited")
	}
}

// Face templates go 1 year after the user's last sign-in or verification, and when the account
// is gone; an active user's template stays.
func TestFaceTemplatesAreDeletedWhenNoLongerKept(t *testing.T) {
	db := testDB(t)
	now := time.Now()
	idle, active := newUser(t, db), newUser(t, db)
	for user, days := range map[string]int{idle: 366, active: 364} {
		at := now.AddDate(0, 0, -days)
		db.Exec(`UPDATE public.users SET created_at = ?, last_login_at = ? WHERE user_id = ?`, at, at, user)
	}
	for user, faceID := range map[string]string{idle: "face-idle", active: "face-active"} {
		if err := db.Exec(`INSERT INTO public.biometric_consents
			(user_id, policy_version, consent_text_hash, provider_face_id) VALUES (?, '2026-12', 'h', ?)`,
			user, faceID).Error; err != nil {
			t.Fatal(err)
		}
	}
	gone := uuid.NewString() // an account deleted since
	face := &fakeFace{stored: []provider.StoredFace{
		{FaceID: "face-idle", UserID: idle},
		{FaceID: "face-active", UserID: active},
		{FaceID: "face-gone", UserID: gone},
	}}

	done, err := PurgeFaceTemplates(context.Background(), db, face, "list", now)
	if err != nil {
		t.Fatal(err)
	}
	if done.Inactive != 1 || done.Orphaned != 1 {
		t.Errorf("deleted %+v, want 1 inactive and 1 orphaned", done)
	}
	deleted := map[string]bool{}
	for _, id := range face.deleted {
		deleted[id] = true
	}
	if !deleted["face-idle"] || !deleted["face-gone"] || deleted["face-active"] {
		t.Errorf("deleted %v", face.deleted)
	}
	var revoked, kept int64
	db.Raw(`SELECT count(*) FROM public.biometric_consents WHERE user_id = ? AND revoked_at IS NOT NULL
		AND provider_face_id IS NULL`, idle).Scan(&revoked)
	db.Raw(`SELECT count(*) FROM public.biometric_consents WHERE user_id = ? AND revoked_at IS NULL
		AND provider_face_id = 'face-active'`, active).Scan(&kept)
	if revoked != 1 || kept != 1 {
		t.Errorf("idle consent ended: %d, active consent kept: %d", revoked, kept)
	}
}

// A face score just under the cutoff, as an old ID photo gives, may send a new photo of
// the ID; a sharper photo that clears the cutoff then verifies in the same session.
func TestFaceNearMissCanBeRetaken(t *testing.T) {
	db := testDB(t)
	user := newUser(t, db)
	face := &fakeFace{similarity: 65}
	session := startedSession(t, db, user, face)
	_, err := upload(db, face, testLicense(), user, session)
	if err == nil || err.Code() != CodeFaceRetake || err.HttpStatus() != http.StatusUnprocessableEntity {
		t.Fatalf("near miss: got %v, want %s", err, CodeFaceRetake)
	}
	if len(face.ended) != 0 {
		t.Fatal("the selfie went before the retake")
	}
	face.similarity = 75
	if _, err := upload(db, face, testLicense(), user, session); err != nil {
		t.Fatalf("clear match after a near miss: %v", err)
	}
	if ok, _ := repositories.IsVerified(db, user, testDay); !ok {
		t.Fatal("not verified")
	}
}

// Near misses share the photo limit: the last allowed photo fails as a mismatch.
func TestLastFaceNearMissEndsTheSession(t *testing.T) {
	db := testDB(t)
	user := newUser(t, db)
	face := &fakeFace{similarity: 65}
	session := startedSession(t, db, user, face)
	var err ServiceErrorInterface
	for photo := 1; photo <= MaxDocPhotosPerSession; photo++ {
		_, err = upload(db, face, testLicense(), user, session)
	}
	if err == nil || err.Code() != CodeFaceMismatch {
		t.Fatalf("got %v, want %s", err, CodeFaceMismatch)
	}
	var reason string
	db.Raw("SELECT failure_reason FROM public.verification_sessions WHERE session_id = ?", session).Scan(&reason)
	if reason != CodeFaceMismatch {
		t.Fatalf("failure_reason = %q", reason)
	}
}

// A photo of a different ID than the one chosen is refused; the right one then verifies.
func TestWrongIDTypeIsRefused(t *testing.T) {
	db := testDB(t)
	user := newUser(t, db)
	face := &fakeFace{similarity: 92}
	session := startedSession(t, db, user, face)
	svc := NewDocumentService(ConfigureDocProviders(fakeDoc{testLicense()}, face), ConfigureDocClock(func() time.Time { return testDay }))
	send := func(chosen string) ServiceErrorInterface {
		_, err := svc.UploadDocument(context.Background(), db, &UploadDocumentParams{
			SessionID: session, UserID: user, DocBytes: []byte("jpeg"), ChosenType: chosen,
		})
		return err
	}
	if err := send(DocPassport); err == nil || err.Code() != CodeDocWrongType {
		t.Fatalf("license sent as a passport: got %v, want %s", err, CodeDocWrongType)
	}
	if ok, _ := repositories.IsVerified(db, user, testDay); ok {
		t.Fatal("verified with the wrong ID type")
	}
	if err := send(DocDriversLicense); err != nil {
		t.Fatalf("license sent as a license: %v", err)
	}
}

// The summary is about the caller only, names what is kept, and forgets it when it goes.
func TestVerificationSummary(t *testing.T) {
	db := testDB(t)
	cfg := config.Get()
	secret, key := cfg.HMACSecret, cfg.EncryptionKey
	cfg.HMACSecret, cfg.EncryptionKey = "test", strings.Repeat("ab", 32)
	t.Cleanup(func() { cfg.HMACSecret, cfg.EncryptionKey = secret, key })
	summary := func(user string) repositories.VerificationSummary {
		s, err := NewConsentService().VerificationSummary(db, user)
		if err != nil {
			t.Fatal(err.Description())
		}
		return *s
	}
	me, other := newUser(t, db), newUser(t, db)
	face := &fakeFace{similarity: 92}
	session := startedSession(t, db, me, face)
	svc := NewDocumentService(ConfigureDocProviders(fakeDoc{testLicense()}, face), ConfigureDocClock(func() time.Time { return testDay }))
	if _, err := svc.UploadDocument(context.Background(), db, &UploadDocumentParams{
		SessionID: session, UserID: me, DocBytes: []byte("jpeg"), Details: &[]string{"dob", "first_name"},
	}); err != nil {
		t.Fatal(err.Description())
	}

	s := summary(me)
	if !s.Verified || s.DocumentType != DocDriversLicense || s.State != "CA, US" || s.City != "Tracy, CA, US" || !s.FaceTemplate ||
		s.ExpiresAt == nil || s.ExpiresAt.UTC().Format("2006-01-02") != "2030-04-02" ||
		strings.Join(s.SavedFields, ",") != "dob,first_name" {
		t.Errorf("verified: %+v", s)
	}
	if s := summary(other); s.Verified || s.ExpiresAt != nil || s.DocumentType != "" || s.State != "" || s.FaceTemplate || len(s.SavedFields) != 0 {
		t.Errorf("another user: %+v", s)
	}

	if err := NewConsentService().DeleteSavedDetails(db, me); err != nil {
		t.Fatal(err.Description())
	}
	yesterday := time.Now().Add(-24 * time.Hour)
	db.Exec(`UPDATE public.users SET id_verification_expires_at = ? WHERE user_id = ?`, yesterday, me)
	db.Exec(`UPDATE public.user_claims SET expires_at = ? WHERE user_id = ?`, yesterday, me)
	if s := summary(me); s.Verified || s.ExpiresAt == nil || s.State != "" || len(s.SavedFields) != 0 {
		t.Errorf("expired, details deleted: %+v", s)
	}
}

// One delete removes everything an ID check kept, ends "verified", touches nobody else, and
// lets the same person verify again. When the provider fails, nothing is deleted.
func TestDeleteIDData(t *testing.T) {
	db := testDB(t)
	cfg := config.Get()
	secret, key := cfg.HMACSecret, cfg.EncryptionKey
	cfg.HMACSecret, cfg.EncryptionKey = "test", strings.Repeat("ab", 32)
	t.Cleanup(func() { cfg.HMACSecret, cfg.EncryptionKey = secret, key })
	me, other := newUser(t, db), newUser(t, db)
	face := &fakeFace{similarity: 92}
	doc := testLicense()
	verify := func(user string, doc provider.DocumentData) {
		t.Helper()
		session := startedSession(t, db, user, face)
		svc := NewDocumentService(ConfigureDocProviders(fakeDoc{doc}, face), ConfigureDocClock(func() time.Time { return testDay }))
		if _, err := svc.UploadDocument(context.Background(), db, &UploadDocumentParams{
			SessionID: session, UserID: user, DocBytes: []byte("jpeg"), Details: &[]string{"dob"},
		}); err != nil {
			t.Fatal(err.Description())
		}
	}
	// How many rows still say something from the ID.
	kept := func(user string) (n int64) {
		t.Helper()
		if err := db.Raw(`SELECT
			(SELECT count(*) FROM public.users WHERE user_id = @u AND (id_verified OR id_verified_at IS NOT NULL OR id_verification_expires_at IS NOT NULL)) +
			(SELECT count(*) FROM public.user_claims WHERE user_id = @u) +
			(SELECT count(*) FROM public.verified_data WHERE user_id = @u) +
			(SELECT count(*) FROM public.identity_hashes WHERE user_id = @u) +
			(SELECT count(*) FROM public.verification_sessions WHERE user_id = @u AND document_type IS NOT NULL) +
			(SELECT count(*) FROM public.biometric_checks WHERE user_id = @u AND entity_value IS NOT NULL) +
			(SELECT count(*) FROM public.biometric_consents WHERE user_id = @u AND (provider_face_id IS NOT NULL OR revoked_at IS NULL))`,
			sql.Named("u", user)).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	verify(me, doc)
	verify(other, testLicense())
	mine, others := kept(me), kept(other)
	if mine < 8 {
		t.Fatalf("only %d rows kept before the delete: the count misses some", mine)
	}
	svc := NewSessionService(ConfigureSessionFace(face), ConfigureSessionClock(func() time.Time { return testDay }))

	face.deleteErr = errors.New("provider down")
	if err := svc.DeleteIDData(context.Background(), db, me); err == nil || err.HttpStatus() != http.StatusBadGateway {
		t.Fatalf("provider down: %v", err)
	}
	if n := kept(me); n != mine {
		t.Fatalf("%d of %d rows left after a failed delete", n, mine)
	}

	face.deleteErr = nil
	if err := svc.DeleteIDData(context.Background(), db, me); err != nil {
		t.Fatal(err.Description())
	}
	if n := kept(me); n != 0 || len(face.deleted) != 1 || face.deleted[0] != "face-"+me {
		t.Fatalf("%d rows left, templates deleted: %v", n, face.deleted)
	}
	if n := kept(other); n != others {
		t.Fatalf("another user has %d of %d rows left", n, others)
	}
	if ok, _ := repositories.IsVerified(db, me, testDay); ok {
		t.Fatal("still verified")
	}
	// That consent was given and withdrawn stays on record.
	var record int64
	db.Raw(`SELECT count(*) FROM public.biometric_consents WHERE user_id = ? AND revoked_at IS NOT NULL`, me).Scan(&record)
	if record != 1 {
		t.Fatalf("consent records: %d, want 1", record)
	}
	// Again changes nothing, and the same ID can verify again.
	if err := svc.DeleteIDData(context.Background(), db, me); err != nil {
		t.Fatal(err.Description())
	}
	verify(me, doc)
	if ok, _ := repositories.IsVerified(db, me, testDay); !ok {
		t.Fatal("could not verify again")
	}
}
