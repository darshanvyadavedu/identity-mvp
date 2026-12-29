package services

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
)

// CurrentPolicyVersion is the biometric consent text users must accept before capture.
// A new version is a new file in consent/ and a new value here; the app shows the same text.
const CurrentPolicyVersion = "2027-03"

// previousPolicies are still accepted, so ID checks keep working in apps that show those
// texts. Everything they promise still holds. Remove them when those apps are gone.
var previousPolicies = map[string]bool{"2026-12": true, "2027-01": true, "2027-02": true}

func acceptedPolicy(version string) bool {
	return version == CurrentPolicyVersion || previousPolicies[version]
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
