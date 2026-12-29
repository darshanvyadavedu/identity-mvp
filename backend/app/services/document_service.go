package services

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"user-authentication/app/models"
	"user-authentication/app/repositories"
	"user-authentication/config"
	"user-authentication/lib/provider"

	"gorm.io/gorm"
)

// UploadDocumentParams holds the input for UploadDocument.
type UploadDocumentParams struct {
	SessionID string
	UserID    string
	DocBytes  []byte
	// ChosenType is the ID the user said they would photograph: DocDriversLicense,
	// DocStateID or DocPassport. Empty (an older app) skips the check.
	ChosenType string
	// Details are the details from the ID to keep, encrypted, once verified. Nil (an
	// older app) means the user is asked afterwards: the text read from the ID then
	// waits CaptureLimit for StoreConsent. Otherwise that text is never stored.
	Details *[]string
}

// UploadDocumentResult holds the output for UploadDocument. It carries only what the app
// shows: no name, birth date, document number or address goes back.
type UploadDocumentResult struct {
	SessionID      string
	DecisionStatus string
	DocumentType   string
	ExpiresOn      string // YYYY-MM-DD, when the verification stops counting
	StateClaim     string // e.g. "CA, US"; empty for passports
	CityClaim      string // e.g. "Tracy, CA, US"
	FaceMatch      FaceMatchSummary
	DetailsSaved   bool
}

// FaceMatchSummary is a lightweight summary returned to the caller.
type FaceMatchSummary struct {
	Similarity float64
	Passed     bool
	Threshold  float64
}

// DocumentServiceInterface defines the contract for document operations.
type DocumentServiceInterface interface {
	UploadDocument(ctx context.Context, db *gorm.DB, params *UploadDocumentParams) (*UploadDocumentResult, ServiceErrorInterface)
}

type documentService struct {
	sessionRepo repositories.VerificationSessionRepoInterface
	checkRepo   repositories.BiometricCheckRepoInterface
	hashRepo    repositories.IdentityHashRepoInterface
	auditRepo   repositories.AuditRepoInterface
	consentRepo repositories.BiometricConsentRepoInterface
	detailsRepo repositories.ConsentRepoInterface
	doc         provider.DocumentProvider
	face        provider.FaceProvider
	now         func() time.Time
	// markVerified records the passed check: the user, their claims and the ID's hash.
	markVerified func(tx *gorm.DB, v verifiedUser) error
}

// verifiedUser is everything saved when a check passes, in one transaction.
type verifiedUser struct {
	UserID      string
	At, Expires time.Time
	State, City string
	DocHash     *models.IdentityHash // nil when the same user verified this ID before
}

// DocumentServiceOption configures a documentService.
type DocumentServiceOption func(*documentService)

// NewDocumentService returns a new DocumentServiceInterface with default dependencies.
func NewDocumentService(opts ...DocumentServiceOption) DocumentServiceInterface {
	svc := &documentService{
		sessionRepo: repositories.NewVerificationSessionRepo(),
		checkRepo:   repositories.NewBiometricCheckRepo(),
		hashRepo:    repositories.NewIdentityHashRepo(),
		auditRepo:   repositories.NewAuditRepo(),
		consentRepo: repositories.NewBiometricConsentRepo(),
		detailsRepo: repositories.NewConsentRepo(),
		doc:         ActiveDoc(),
		face:        ActiveFace(),
		now:         time.Now,
	}
	svc.markVerified = svc.saveVerified
	for _, opt := range opts {
		opt(svc)
	}
	return svc
}

func ConfigureDocSessionRepo(r repositories.VerificationSessionRepoInterface) DocumentServiceOption {
	return func(s *documentService) { s.sessionRepo = r }
}

func ConfigureDocCheckRepo(r repositories.BiometricCheckRepoInterface) DocumentServiceOption {
	return func(s *documentService) { s.checkRepo = r }
}

func ConfigureDocHashRepo(r repositories.IdentityHashRepoInterface) DocumentServiceOption {
	return func(s *documentService) { s.hashRepo = r }
}

func ConfigureDocAuditRepo(r repositories.AuditRepoInterface) DocumentServiceOption {
	return func(s *documentService) { s.auditRepo = r }
}

func ConfigureDocConsentRepo(r repositories.BiometricConsentRepoInterface) DocumentServiceOption {
	return func(s *documentService) { s.consentRepo = r }
}

func ConfigureDocProviders(doc provider.DocumentProvider, face provider.FaceProvider) DocumentServiceOption {
	return func(s *documentService) { s.doc, s.face = doc, face }
}

func ConfigureDocClock(now func() time.Time) DocumentServiceOption {
	return func(s *documentService) { s.now = now }
}

// ConfigureDocMarkVerified replaces the transaction that records a pass (for testing).
func ConfigureDocMarkVerified(f func(tx *gorm.DB, v verifiedUser) error) DocumentServiceOption {
	return func(s *documentService) { s.markVerified = f }
}

var failureMessages = map[string]string{
	CodeDocUnsupported:    "Please use a US driver's license, a US state ID or a passport.",
	CodeDocUnreadable:     "We couldn't read your ID. Take the photo again in good light, with the whole card in view.",
	CodeDocRetake:         "We couldn't read your ID. Take the photo again in good light, with the whole card in view.",
	CodeDocExpired:        "This ID has expired. Please use a valid one.",
	CodeUnder18:           "You must be 18 or older to verify.",
	CodeFaceMismatch:      "Your selfie doesn't match the photo on your ID.",
	CodeDocWrongType:      "That isn't the ID you chose. Take a photo of it, or go back and choose the ID you have.",
	CodeFaceRetake:        "We couldn't match the photo on your ID to your selfie. Take the photo again in bright, even light, with no glare on the face.",
	CodeDuplicateIdentity: "This ID or face is already used to verify another account.",
}

func errSessionExpired() ServiceErrorInterface {
	return ErrCoded(CodeSessionExpired,
		"This took too long, so it has to be started again.", http.StatusGone)
}

func (svc *documentService) UploadDocument(ctx context.Context, db *gorm.DB, params *UploadDocumentParams) (*UploadDocumentResult, ServiceErrorInterface) {
	cfg := config.Get()
	now := svc.now()
	if params.Details != nil {
		if err := checkStorable(*params.Details); err != nil {
			return nil, err
		}
	}

	// 1. Load session and verify state.
	session, err := svc.sessionRepo.GetBySessionAndUser(db, params.SessionID, params.UserID)
	if err != nil {
		return nil, ErrNotFound("session not found")
	}
	if session.FailureReason == CodeSessionExpired {
		return nil, errSessionExpired()
	}
	if session.Status != models.SessionStatusLivenessPassed {
		return nil, ErrCoded(CodeLivenessRequired, "Complete the live selfie check first.", http.StatusBadRequest)
	}

	// Once decided, the provider's copy of the selfie, the only one, goes too. If this
	// fails, the clean-up tries again. A dropped connection doesn't stop it.
	forgetSelfie := func() {
		if err := deleteProviderSession(context.WithoutCancel(ctx), db, svc.face, session.SessionID, session.ProviderSessionID); err != nil {
			slog.Error("[document] deleting the provider's session failed", "error", err.Error())
		}
	}
	expired := func() (*UploadDocumentResult, ServiceErrorInterface) {
		_ = svc.sessionRepo.Finish(db, params.SessionID, string(models.DecisionStatusFailed), "", CodeSessionExpired)
		if err := svc.checkRepo.PurgeSession(db, params.SessionID, false); err != nil {
			slog.Error("[document] deleting an expired session's data failed", "error", err.Error())
		}
		forgetSelfie()
		svc.audit(db, params, "session_expired", nil)
		return nil, errSessionExpired()
	}

	// 2. The selfie counts only for CaptureLimit. After that it is deleted, and the
	// user starts again with a new one.
	livenessCheck, err := svc.checkRepo.GetBySessionAndType(db, params.SessionID, models.EntityTypeLiveness)
	if err != nil {
		return nil, ErrInternalServer("liveness check record not found")
	}
	if now.Sub(livenessCheck.UpdatedAt) > CaptureLimit || session.ProviderSessionID == "" {
		return expired()
	}

	// Every failure ends the session and deletes what was captured.
	fail := func(code, docType string) (*UploadDocumentResult, ServiceErrorInterface) {
		_ = svc.sessionRepo.Finish(db, params.SessionID, string(models.DecisionStatusFailed), docType, code)
		_ = svc.checkRepo.PurgeSession(db, params.SessionID, false)
		forgetSelfie()
		svc.audit(db, params, "document_rejected", map[string]any{"reason": code, "documentType": docType})
		status := http.StatusUnprocessableEntity
		if code == CodeDuplicateIdentity {
			status = http.StatusConflict
		}
		return nil, ErrCoded(code, failureMessages[code], status)
	}

	// 3. Read the document. Only the parsed fields are kept, never the provider's raw answer.
	docAttempts, _ := svc.checkRepo.CountBySessionAndType(db, params.SessionID, models.EntityTypeDocScan)
	docCheck, err := svc.checkRepo.Create(db, &models.BiometricCheck{
		SessionID:     params.SessionID,
		UserID:        params.UserID,
		EntityType:    models.EntityTypeDocScan,
		Status:        models.CheckStatusPending,
		AttemptNumber: int(docAttempts) + 1,
	})
	if err != nil {
		return nil, ErrInternalServer("create doc scan check: " + err.Error())
	}
	docData, _, docErr := svc.doc.AnalyzeID(ctx, params.DocBytes)
	// A photo that couldn't be read may be taken again, in the same session, so the
	// selfie doesn't have to be repeated. The last allowed photo ends the session.
	unreadable := func(docType, missing string) (*UploadDocumentResult, ServiceErrorInterface) {
		_ = svc.checkRepo.UpdateStatus(db, docCheck.CheckID, models.CheckStatusFailed)
		slog.Info("[document] unreadable", "missing", missing, "documentType", docType,
			"photo", docAttempts+1, "of", MaxDocPhotosPerSession)
		if docAttempts+1 >= MaxDocPhotosPerSession {
			return fail(CodeDocUnreadable, docType)
		}
		svc.audit(db, params, "document_retake", map[string]any{"missing": missing, "documentType": docType})
		return nil, ErrCoded(CodeDocRetake, failureMessages[CodeDocRetake], http.StatusUnprocessableEntity)
	}

	if docErr != nil || docData == nil {
		if docErr != nil {
			slog.Warn("[document] provider error", "error", docErr.Error())
		}
		return unreadable("", "document")
	}

	// 4. The ID rules: accepted type, readable, not expired, 18+.
	checked, code := checkDocument(docData, now, cfg.NonUSLicenseAllowed(params.UserID))
	if code == CodeDocUnreadable {
		// checked is empty here; the type as read, if any, is still worth logging.
		return unreadable(docData.DocumentType, unreadableField(docData))
	}
	if code == "" && params.ChosenType != "" && params.ChosenType != checked.Type {
		// A passport photographed after choosing "driver's license", say. The photo is
		// refused; another may be taken, within the same photo limit.
		_ = svc.checkRepo.UpdateStatus(db, docCheck.CheckID, models.CheckStatusFailed)
		slog.Info("[document] wrong type", "chosen", params.ChosenType, "read", checked.Type,
			"photo", docAttempts+1, "of", MaxDocPhotosPerSession)
		// The last allowed photo ends the session, under a code that does not offer a retake.
		if docAttempts+1 >= MaxDocPhotosPerSession {
			return fail(CodeDocUnsupported, checked.Type)
		}
		svc.audit(db, params, "document_retake", map[string]any{"wrongType": checked.Type, "chosen": params.ChosenType})
		return nil, ErrCoded(CodeDocWrongType, failureMessages[CodeDocWrongType], http.StatusUnprocessableEntity)
	}
	if code != "" {
		_ = svc.checkRepo.UpdateStatus(db, docCheck.CheckID, models.CheckStatusFailed)
		return fail(code, checked.Type)
	}
	_ = svc.checkRepo.UpdateStatus(db, docCheck.CheckID, models.CheckStatusSucceeded)
	if params.Details == nil {
		entityJSON, _ := json.Marshal(docData)
		_ = svc.checkRepo.UpdateEntityValue(db, docCheck.CheckID, entityJSON, nil, nil)
	}

	// 5. One ID, one account: a blind index of the document's type, issuer and number.
	docKey := checked.Type + "|" + checked.Region + "|" + normalizeDocNumber(docData.IDNumber)
	blindIdx := computeHMAC(docKey, cfg.HMACSecret)
	var docHash *models.IdentityHash
	existing, findErr := svc.hashRepo.FindByFieldAndBlindIndex(db, "document", blindIdx)
	switch {
	case findErr == nil && existing != nil && existing.UserID != params.UserID:
		return fail(CodeDuplicateIdentity, checked.Type)
	case findErr == nil && existing != nil:
		// The same user verifying again, e.g. after the ID was renewed.
	default:
		docHash = &models.IdentityHash{
			UserID:     params.UserID,
			FieldName:  "document",
			HashValue:  computeHMAC(docKey, params.UserID+":"+cfg.HMACSecret),
			BlindIndex: blindIdx,
			HashAlgo:   "hmac-sha256",
		}
	}

	// 6. Face match: the live selfie against the ID photo. The selfie comes from the
	// provider, and stays in memory only.
	selfie, err := svc.face.GetLivenessResult(ctx, session.ProviderSessionID)
	switch {
	case errors.Is(err, provider.ErrSessionGone):
		return expired()
	case err != nil:
		return nil, ErrBadGateway("get the selfie: " + err.Error())
	case !selfie.Complete || selfie.Verdict != "live" || selfie.ReferenceImage == "":
		return nil, ErrBadGateway("the provider sent no live selfie")
	}
	refBytes, err := dataURLToBytes(selfie.ReferenceImage)
	if err != nil {
		return nil, ErrInternalServer("decode the selfie: " + err.Error())
	}
	fmAttempts, _ := svc.checkRepo.CountBySessionAndType(db, params.SessionID, models.EntityTypeFaceMatch)
	fmCheck, err := svc.checkRepo.Create(db, &models.BiometricCheck{
		SessionID:     params.SessionID,
		UserID:        params.UserID,
		EntityType:    models.EntityTypeFaceMatch,
		Status:        models.CheckStatusPending,
		AttemptNumber: int(fmAttempts) + 1,
	})
	if err != nil {
		return nil, ErrInternalServer("create face match check: " + err.Error())
	}
	// Smaller copies for face detection: much faster to upload, as good to match.
	refBytes = faceImage(refBytes)
	match, fmErr := svc.face.CompareFaces(ctx, refBytes, faceImage(params.DocBytes))
	if fmErr != nil {
		_ = svc.checkRepo.UpdateStatus(db, fmCheck.CheckID, models.CheckStatusFailed)
		return nil, ErrBadGateway("face match: " + fmErr.Error())
	}
	fmEntityJSON, _ := json.Marshal(models.FaceMatchEntityValue{Confidence: match.Similarity / 100.0, Passed: match.Passed})
	_ = svc.checkRepo.UpdateEntityValue(db, fmCheck.CheckID, fmEntityJSON, nil, nil)
	if !match.Passed {
		_ = svc.checkRepo.UpdateStatus(db, fmCheck.CheckID, models.CheckStatusFailed)
		score, cutoff := match.Similarity/100.0, match.Threshold/100.0
		slog.Info("[document] face mismatch", "score", score, "cutoff", cutoff,
			"photo", docAttempts+1, "of", MaxDocPhotosPerSession)
		// A near miss may send a new photo of the ID, within the same photo limit.
		if faceNearMiss(score, cutoff) && docAttempts+1 < MaxDocPhotosPerSession {
			_ = svc.checkRepo.UpdateStatus(db, docCheck.CheckID, models.CheckStatusFailed)
			svc.audit(db, params, "face_retake", map[string]any{"documentType": checked.Type})
			return nil, ErrCoded(CodeFaceRetake, failureMessages[CodeFaceRetake], http.StatusUnprocessableEntity)
		}
		return fail(CodeFaceMismatch, checked.Type)
	}
	_ = svc.checkRepo.UpdateStatus(db, fmCheck.CheckID, models.CheckStatusSucceeded)

	// 7. One face, one account.
	collectionID := cfg.CollectionID()
	search, searchErr := svc.face.SearchFacesByImage(ctx, refBytes, collectionID)
	if searchErr == nil && search != nil && search.Found {
		if search.MatchedUserID != params.UserID {
			return fail(CodeDuplicateIdentity, checked.Type)
		}
		// The same user verifying again: replace the old template.
		_ = svc.face.DeleteFace(ctx, collectionID, search.FaceID)
	}

	// 8. Passed: the user, their claims, the ID's hash and the session, all or nothing.
	state, city := locationClaims(docData, checked.Type)
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := svc.markVerified(tx, verifiedUser{
			UserID: params.UserID, At: now, Expires: checked.Expiry,
			State: state, City: city, DocHash: docHash,
		}); err != nil {
			return err
		}
		return svc.sessionRepo.Finish(tx, params.SessionID, string(models.DecisionStatusVerified), checked.Type, "")
	})
	if err != nil {
		return nil, ErrInternalServer("save verification: " + err.Error())
	}

	// 9. Enroll the face for future duplicate checks, under the consent that allows it.
	if faceID, err := svc.face.IndexFace(ctx, refBytes, collectionID, params.UserID); err == nil && faceID != "" && session.ConsentID != "" {
		_ = svc.consentRepo.SetFaceID(db, session.ConsentID, faceID)
	}

	// 10. The decision is made: the selfie goes now. With an older app, the text read from
	// the ID stays for its "save my details" step, and goes after CaptureLimit.
	forgetSelfie()
	_ = svc.checkRepo.PurgeSession(db, params.SessionID, params.Details == nil)
	saved := false
	if params.Details != nil && len(*params.Details) > 0 {
		// The user is verified either way.
		if err := storeDetails(db, svc.detailsRepo, params.UserID, params.SessionID, *params.Details, docData); err != nil {
			slog.Error("[document] saving the chosen details failed", "error", err.Error())
		} else {
			saved = true
			svc.audit(db, params, "consent_stored", map[string]any{"fields": *params.Details})
		}
	}
	svc.audit(db, params, "document_verified", map[string]any{
		"documentType": checked.Type, "similarity": match.Similarity, "stateClaim": state != "",
	})

	return &UploadDocumentResult{
		SessionID:      params.SessionID,
		DecisionStatus: string(models.DecisionStatusVerified),
		DocumentType:   checked.Type,
		ExpiresOn:      checked.Expiry.Format("2006-01-02"),
		StateClaim:     state,
		CityClaim:      city,
		FaceMatch:      FaceMatchSummary{Similarity: match.Similarity, Passed: true, Threshold: match.Threshold},
		DetailsSaved:   saved,
	}, nil
}

// saveVerified is the default markVerified.
func (svc *documentService) saveVerified(tx *gorm.DB, v verifiedUser) error {
	if err := repositories.MarkVerified(tx, v.UserID, v.At, v.Expires); err != nil {
		return err
	}
	for claimType, value := range map[string]string{"state": v.State, "city": v.City} {
		if value == "" {
			continue
		}
		if err := repositories.SetVerifiedClaim(tx, v.UserID, claimType, value, v.Expires); err != nil {
			return err
		}
	}
	if v.DocHash != nil {
		return svc.hashRepo.Create(tx, v.DocHash)
	}
	return nil
}

func (svc *documentService) audit(db *gorm.DB, params *UploadDocumentParams, action string, details map[string]any) {
	raw, _ := json.Marshal(details)
	_ = svc.auditRepo.Create(db, &models.AuditLog{
		UserID: params.UserID, Action: action, SessionID: params.SessionID, Details: raw,
	})
}

// normalizeDocNumber removes spaces and dashes, which IDs print inconsistently.
func normalizeDocNumber(s string) string {
	return strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(s)))
}
