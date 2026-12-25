package services

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"user-authentication/app/models"
	"user-authentication/app/repositories"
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
}

func (f *fakeFace) CreateLivenessSession(context.Context, string) (*provider.CreateSessionResult, error) {
	return &provider.CreateSessionResult{ProviderSessionID: "prov-" + uuid.NewString(), AuthToken: "tok"}, nil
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
	f.deleted = append(f.deleted, faceID)
	return nil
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
	img := "data:image/jpeg;base64,/9j/AA=="
	if err := repositories.NewBiometricCheckRepo().UpdateEntityValue(db, check.CheckID, []byte(`{}`), nil, &img); err != nil {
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
			if kept != 0 {
				t.Fatalf("kept captured data after a failure")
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
