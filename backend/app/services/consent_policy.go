package services

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
)

// CurrentPolicyVersion is the biometric consent text users must accept before capture.
// A new version is a new file in consent/ and a new value here; the app shows the same text.
const CurrentPolicyVersion = "2027-01"

// previousPolicyVersion is still accepted, so ID checks keep working in apps that show
// that text. Everything it promises still holds: its limits are longer. Remove it when
// those apps are gone.
const previousPolicyVersion = "2026-12"

func acceptedPolicy(version string) bool {
	return version == CurrentPolicyVersion || version == previousPolicyVersion
}

//go:embed consent/*.txt
var consentTexts embed.FS

// ConsentText returns the consent text of a policy version, or false if there is none.
func ConsentText(version string) (string, bool) {
	b, err := consentTexts.ReadFile("consent/" + version + ".txt")
	if err != nil {
		return "", false
	}
	return string(b), true
}

// consentTextHash identifies the exact text a user agreed to.
func consentTextHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
