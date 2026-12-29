package services

import (
	"strings"
	"time"

	"user-authentication/lib/provider"
)

// Accepted documents. Each is a government photo ID, so the face can be matched to it.
const (
	DocDriversLicense = "drivers_license"
	DocStateID        = "state_id"
	DocPassport       = "passport"
)

// MinAge is the youngest a user may be to verify.
const MinAge = 18

// Codes the app shows a specific screen for. They are the "code" of the error body.
const (
	CodeConsentRequired   = "BIOMETRIC_CONSENT_REQUIRED"
	CodeTooManyAttempts   = "TOO_MANY_ATTEMPTS"
	CodeAlreadyVerified   = "ALREADY_VERIFIED"
	CodeLivenessRequired  = "LIVENESS_REQUIRED"
	CodeDocUnsupported    = "DOC_UNSUPPORTED"
	CodeDocUnreadable     = "DOC_UNREADABLE"
	CodeDocRetake         = "DOC_RETAKE"
	CodeFaceRetake        = "FACE_RETAKE"
	CodeDocWrongType      = "DOC_WRONG_TYPE"
	CodeDocExpired        = "DOC_EXPIRED"
	CodeUnder18           = "UNDER_18"
	CodeFaceMismatch      = "FACE_MISMATCH"
	CodeDuplicateIdentity = "DUPLICATE_IDENTITY"
)

// checkedDocument is what the rules keep from an ID: enough to decide and to record the
// outcome, nothing more.
type checkedDocument struct {
	Type   string
	Expiry time.Time
	Region string // issuing state for US IDs, issuing country for passports
}

// checkDocument applies the ID rules to what was read from the document. It returns the
// failure code, or "" when the document is acceptable on the given day. Driver's licenses
// from outside the US are refused unless allowNonUS.
func checkDocument(doc *provider.DocumentData, now time.Time, allowNonUS bool) (checkedDocument, string) {
	// No ID found in the photo at all: blurry, cut off or glare, not a wrong ID.
	if strings.TrimSpace(doc.DocumentType) == "" {
		return checkedDocument{}, CodeDocUnreadable
	}
	country := normalizeCountry(doc.IssuingCountry)
	docType, ok := normalizeDocType(doc.DocumentType, country)
	if !ok {
		return checkedDocument{}, CodeDocUnsupported
	}
	foreignLicense := docType == DocDriversLicense && !usLicense(doc, country)
	if foreignLicense && !allowNonUS {
		return checkedDocument{}, CodeDocUnsupported
	}
	if strings.TrimSpace(doc.IDNumber) == "" {
		return checkedDocument{}, CodeDocUnreadable
	}
	expiry, err := parseDocDate(doc.Expiry)
	if err != nil {
		return checkedDocument{}, CodeDocUnreadable
	}
	dob, err := parseDocDate(doc.DOB)
	if err != nil {
		return checkedDocument{}, CodeDocUnreadable
	}
	// An ID is valid through its expiry date.
	if now.After(expiry.AddDate(0, 0, 1)) {
		return checkedDocument{}, CodeDocExpired
	}
	if ageOn(dob, now) < MinAge {
		return checkedDocument{}, CodeUnder18
	}
	region := country
	if docType != DocPassport && !foreignLicense {
		region = usState(doc.Region)
		if region == "" {
			region = usState(doc.State)
		}
	}
	return checkedDocument{Type: docType, Expiry: expiry, Region: region}, ""
}

// usLicense reports whether a driver's license was issued in the US: the provider says
// so, or, when it read no country, the license names a US state or a US ZIP code.
func usLicense(doc *provider.DocumentData, country string) bool {
	if country != "" {
		return country == "US"
	}
	return usState(doc.Region) != "" || usState(doc.State) != "" || endsWithZIP(doc.Address)
}

// normalizeDocType maps a provider's document type to an accepted one. US driver's licenses
// and state IDs must be issued in the US; passports may come from any country.
func normalizeDocType(raw, country string) (string, bool) {
	t := strings.ToLower(raw)
	switch {
	case strings.Contains(t, "passport") && !strings.Contains(t, "card"):
		return DocPassport, true
	case strings.Contains(t, "driver"):
		// Where it was issued is checked by usLicense.
		return DocDriversLicense, true
	case strings.Contains(t, "nationalidentitycard"), strings.Contains(t, "stateid"), strings.Contains(t, "state_id"):
		return DocStateID, country == "US"
	}
	return "", false
}

var docDateLayouts = []string{"2006-01-02", "01/02/2006", "01-02-2006", "2006/01/02", "01/02/06", "02 Jan 2006", "Jan 02, 2006"}

func parseDocDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	var err error
	for _, layout := range docDateLayouts {
		var t time.Time
		if t, err = time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, err
}

// ageOn returns the age in whole years on the given day.
func ageOn(dob, now time.Time) int {
	years := now.Year() - dob.Year()
	if now.Month() < dob.Month() || (now.Month() == dob.Month() && now.Day() < dob.Day()) {
		years--
	}
	return years
}

func normalizeCountry(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "", "UNKNOWN":
		return ""
	case "US", "USA", "UNITED STATES", "UNITED STATES OF AMERICA":
		return "US"
	default:
		return strings.ToUpper(strings.TrimSpace(s))
	}
}

// locationClaims returns the state and city claims an address supports, written the one way
// they are counted: "CA, US" and "Tracy, CA, US". Empty when the address can't support them.
// Only these leave the service; the street, ZIP code and full address are never stored.
func locationClaims(doc *provider.DocumentData, docType string) (state, city string) {
	country := normalizeCountry(doc.IssuingCountry)
	if docType == DocPassport || (country != "" && country != "US") {
		return "", ""
	}
	st := usState(doc.State)
	c := strings.TrimSpace(doc.City)
	if st == "" || c == "" {
		// The provider did not split the address: take "…, City, ST 12345" from its last line.
		// Unless the ID is known to be from the US, only a US ZIP code makes the line a US
		// address: "DHAR, MP" on an Indian licence is not the Northern Mariana Islands.
		pc, pst := splitCityState(doc.Address)
		if country != "US" && !endsWithZIP(doc.Address) {
			pc, pst = "", ""
		}
		if st == "" {
			st = pst
		}
		if c == "" && pst == st {
			c = pc
		}
	}
	if st == "" {
		return "", ""
	}
	state = st + ", US"
	if c = titleCase(strings.TrimRight(c, ".,;: ")); c != "" {
		city = c + ", " + st + ", US"
	}
	return state, city
}

// splitCityState reads "City, ST 12345" (or "City ST 12345") from the end of an address.
func splitCityState(address string) (city, state string) {
	lines := strings.FieldsFunc(address, func(r rune) bool { return r == '\n' })
	if len(lines) == 0 {
		return "", ""
	}
	last := strings.TrimSpace(lines[len(lines)-1])
	parts := strings.Split(last, ",")
	tail := strings.Fields(parts[len(parts)-1])
	// Drop a ZIP code at the end.
	if n := len(tail); n > 0 && isZIP(tail[n-1]) {
		tail = tail[:n-1]
	}
	if len(tail) == 0 {
		return "", ""
	}
	state = usState(tail[len(tail)-1])
	if state == "" {
		return "", ""
	}
	if len(parts) >= 2 {
		city = strings.TrimSpace(parts[len(parts)-2])
		// "123 Main St, Tracy, CA" → the city is the part just before the state.
		if len(tail) > 1 {
			city = strings.Join(tail[:len(tail)-1], " ")
		}
	} else if len(tail) > 1 {
		city = strings.Join(tail[:len(tail)-1], " ")
	}
	return city, state
}

// endsWithZIP reports whether an address's last line ends with a US ZIP code.
func endsWithZIP(address string) bool {
	fields := strings.Fields(address)
	return len(fields) > 0 && isZIP(fields[len(fields)-1])
}

func isZIP(s string) bool {
	s = strings.SplitN(s, "-", 2)[0]
	if len(s) != 5 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func titleCase(s string) string {
	words := strings.Fields(strings.ToLower(s))
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// usState returns the two-letter code for a US state, DC or territory, from a code or name.
func usState(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	if _, ok := usStates[s]; ok {
		return s
	}
	for code, name := range usStates {
		if name == s {
			return code
		}
	}
	return ""
}

var usStates = map[string]string{
	"AL": "ALABAMA", "AK": "ALASKA", "AZ": "ARIZONA", "AR": "ARKANSAS", "CA": "CALIFORNIA",
	"CO": "COLORADO", "CT": "CONNECTICUT", "DE": "DELAWARE", "DC": "DISTRICT OF COLUMBIA",
	"FL": "FLORIDA", "GA": "GEORGIA", "HI": "HAWAII", "ID": "IDAHO", "IL": "ILLINOIS",
	"IN": "INDIANA", "IA": "IOWA", "KS": "KANSAS", "KY": "KENTUCKY", "LA": "LOUISIANA",
	"ME": "MAINE", "MD": "MARYLAND", "MA": "MASSACHUSETTS", "MI": "MICHIGAN", "MN": "MINNESOTA",
	"MS": "MISSISSIPPI", "MO": "MISSOURI", "MT": "MONTANA", "NE": "NEBRASKA", "NV": "NEVADA",
	"NH": "NEW HAMPSHIRE", "NJ": "NEW JERSEY", "NM": "NEW MEXICO", "NY": "NEW YORK",
	"NC": "NORTH CAROLINA", "ND": "NORTH DAKOTA", "OH": "OHIO", "OK": "OKLAHOMA", "OR": "OREGON",
	"PA": "PENNSYLVANIA", "RI": "RHODE ISLAND", "SC": "SOUTH CAROLINA", "SD": "SOUTH DAKOTA",
	"TN": "TENNESSEE", "TX": "TEXAS", "UT": "UTAH", "VT": "VERMONT", "VA": "VIRGINIA",
	"WA": "WASHINGTON", "WV": "WEST VIRGINIA", "WI": "WISCONSIN", "WY": "WYOMING",
	"PR": "PUERTO RICO", "GU": "GUAM", "VI": "VIRGIN ISLANDS", "AS": "AMERICAN SAMOA",
	"MP": "NORTHERN MARIANA ISLANDS",
}

// MaxDocPhotosPerSession is how many photos of an ID one session may send before an
// unreadable one ends it.
const MaxDocPhotosPerSession = 3

// FaceNearMissMargin is how far below the face-match cutoff a score may fall and still
// be offered a new photo of the ID, rather than failing. An old or worn ID photo often
// scores just under the cutoff; a sharper photo of it usually clears it. Scores lower
// than this fail at once.
const FaceNearMissMargin = 0.10

// faceNearMiss reports whether a face-match score, 0 to 1, missed the cutoff by no more
// than FaceNearMissMargin.
func faceNearMiss(score, cutoff float64) bool {
	return score < cutoff && score >= cutoff-FaceNearMissMargin-1e-9 // 1e-9: float rounding
}

// unreadableField names what couldn't be read from an ID, for the logs. Never a value.
func unreadableField(doc *provider.DocumentData) string {
	switch {
	case strings.TrimSpace(doc.DocumentType) == "":
		return "whole document"
	case strings.TrimSpace(doc.IDNumber) == "":
		return "document number"
	case func() bool { _, err := parseDocDate(doc.Expiry); return err != nil }():
		return "expiry date"
	case func() bool { _, err := parseDocDate(doc.DOB); return err != nil }():
		return "birth date"
	}
	return "unknown"
}
