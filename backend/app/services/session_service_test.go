package services

import (
	"context"
	"net/http"
	"testing"
	"time"

	"user-authentication/app/models"
	"user-authentication/app/repositories"

	"gorm.io/gorm"
)

type countingSessions struct {
	repositories.VerificationSessionRepoInterface
	recent int64
}

func (c countingSessions) CountSince(*gorm.DB, string, time.Time) (int64, error) {
	return c.recent, nil
}

func TestCreateSessionRefusals(t *testing.T) {
	notVerified := func(*gorm.DB, string, time.Time) (bool, error) { return false, nil }
	verified := func(*gorm.DB, string, time.Time) (bool, error) { return true, nil }
	tests := []struct {
		name       string
		params     CreateSessionParams
		isVerified func(*gorm.DB, string, time.Time) (bool, error)
		recent     int64
		code       string
		status     int
	}{
		{"no consent", CreateSessionParams{UserID: "u"}, notVerified, 0, CodeConsentRequired, http.StatusBadRequest},
		{"declined", CreateSessionParams{UserID: "u", PolicyVersion: CurrentPolicyVersion}, notVerified, 0, CodeConsentRequired, http.StatusBadRequest},
		{"old policy", CreateSessionParams{UserID: "u", ConsentAccepted: true, PolicyVersion: "2020-01"}, notVerified, 0, CodeConsentRequired, http.StatusBadRequest},
		{"already verified", CreateSessionParams{UserID: "u", ConsentAccepted: true, PolicyVersion: CurrentPolicyVersion}, verified, 0, CodeAlreadyVerified, http.StatusConflict},
		{"fourth try", CreateSessionParams{UserID: "u", ConsentAccepted: true, PolicyVersion: CurrentPolicyVersion}, notVerified, MaxAttemptsPerDay, CodeTooManyAttempts, http.StatusTooManyRequests},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewSessionService(
				ConfigureSessionRepo(countingSessions{recent: tc.recent}),
				ConfigureSessionVerifiedCheck(tc.isVerified),
				ConfigureSessionFace(nil), // must not be reached
			)
			_, err := svc.CreateSession(context.Background(), nil, &tc.params)
			if err == nil || err.Code() != tc.code || err.HttpStatus() != tc.status {
				t.Fatalf("got %v, want %s/%d", err, tc.code, tc.status)
			}
		})
	}
}

func TestConsentTextIsEmbedded(t *testing.T) {
	text, ok := ConsentText(CurrentPolicyVersion)
	if !ok || len(text) < 500 {
		t.Fatalf("consent text for %s missing or too short", CurrentPolicyVersion)
	}
	if consentTextHash(text) == consentTextHash(text+" ") {
		t.Fatal("hash ignores changes")
	}
	_ = models.SessionStatusPending
}

// Installed apps show the previous text until they are updated.
func TestPreviousConsentIsStillAccepted(t *testing.T) {
	for version, want := range map[string]bool{CurrentPolicyVersion: true, "2026-12": true, "2027-01": true, "2027-02": true, "2020-01": false, "": false} {
		if acceptedPolicy(version) != want {
			t.Errorf("%q accepted: %v, want %v", version, !want, want)
		}
	}
	for version := range previousPolicies {
		if _, ok := ConsentText(version); !ok {
			t.Errorf("the text of %s is gone, so its hash can't be stored", version)
		}
	}
}
