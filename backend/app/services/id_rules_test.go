package services

import (
	"testing"
	"time"

	"user-authentication/config"
	"user-authentication/lib/provider"
)

var ruleDay = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func validDL() provider.DocumentData {
	return provider.DocumentData{
		DocumentType:   "idDocument.driverLicense",
		IssuingCountry: "USA",
		Region:         "CA",
		IDNumber:       "D1234567",
		DOB:            "1990-04-02",
		Expiry:         "2030-04-02",
		Address:        "123 Main St\nTracy, CA 95376",
	}
}

func TestCheckDocument(t *testing.T) {
	tests := []struct {
		name     string
		change   func(*provider.DocumentData)
		wantCode string
		wantType string
	}{
		{"driver's license", func(*provider.DocumentData) {}, "", DocDriversLicense},
		{"US state ID", func(d *provider.DocumentData) { d.DocumentType = "idDocument.nationalIdentityCard" }, "", DocStateID},
		{"foreign passport", func(d *provider.DocumentData) {
			d.DocumentType, d.IssuingCountry = "idDocument.passport", "IND"
		}, "", DocPassport},
		{"foreign national ID", func(d *provider.DocumentData) {
			d.DocumentType, d.IssuingCountry = "idDocument.nationalIdentityCard", "IND"
		}, CodeDocUnsupported, ""},
		{"foreign driver's license", func(d *provider.DocumentData) { d.IssuingCountry = "CAN" }, CodeDocUnsupported, ""},
		{"license, no country, US address", func(d *provider.DocumentData) { d.IssuingCountry, d.Region = "", "" }, "", DocDriversLicense},
		{"license, no country, no US sign", func(d *provider.DocumentData) {
			d.IssuingCountry, d.Region, d.Address = "", "", "A/E 1 Housing Board\nDHAR, MP"
		}, CodeDocUnsupported, ""},
		{"passport card", func(d *provider.DocumentData) { d.DocumentType = "idDocument.passportCard" }, CodeDocUnsupported, ""},
		{"residence permit", func(d *provider.DocumentData) { d.DocumentType = "idDocument.residencePermit" }, CodeDocUnsupported, ""},
		{"no ID found", func(d *provider.DocumentData) { d.DocumentType = "" }, CodeDocUnreadable, ""},
		{"unknown type", func(d *provider.DocumentData) { d.DocumentType = "idDocument.other" }, CodeDocUnsupported, ""},
		{"no number", func(d *provider.DocumentData) { d.IDNumber = " " }, CodeDocUnreadable, ""},
		{"no birth date", func(d *provider.DocumentData) { d.DOB = "" }, CodeDocUnreadable, ""},
		{"no expiry", func(d *provider.DocumentData) { d.Expiry = "soon" }, CodeDocUnreadable, ""},
		{"expired yesterday", func(d *provider.DocumentData) { d.Expiry = "2026-12-24" }, CodeDocExpired, ""},
		{"expires today", func(d *provider.DocumentData) { d.Expiry = "12/25/2026" }, "", DocDriversLicense},
		{"17, turns 18 tomorrow", func(d *provider.DocumentData) { d.DOB = "2008-12-26" }, CodeUnder18, ""},
		{"turns 18 today", func(d *provider.DocumentData) { d.DOB = "12/25/2008" }, "", DocDriversLicense},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			doc := validDL()
			tc.change(&doc)
			got, code := checkDocument(&doc, ruleDay)
			if code != tc.wantCode {
				t.Fatalf("code = %q, want %q", code, tc.wantCode)
			}
			if got.Type != tc.wantType {
				t.Fatalf("type = %q, want %q", got.Type, tc.wantType)
			}
		})
	}
}

func TestCheckDocumentRegion(t *testing.T) {
	doc := validDL()
	doc.Region = "California"
	got, _ := checkDocument(&doc, ruleDay)
	if got.Region != "CA" {
		t.Fatalf("region = %q, want CA", got.Region)
	}
	doc.DocumentType, doc.IssuingCountry = "idDocument.passport", "IND"
	got, _ = checkDocument(&doc, ruleDay)
	if got.Region != "IND" {
		t.Fatalf("passport region = %q, want IND", got.Region)
	}
}

func TestLocationClaims(t *testing.T) {
	tests := []struct {
		name                string
		doc                 provider.DocumentData
		docType             string
		wantState, wantCity string
	}{
		{"split address", provider.DocumentData{City: "TRACY", State: "CA"}, DocDriversLicense, "CA, US", "Tracy, CA, US"},
		{"state by name", provider.DocumentData{City: "san jose", State: "California"}, DocStateID, "CA, US", "San Jose, CA, US"},
		{"printed two lines", provider.DocumentData{Address: "123 Main St\nTRACY, CA 95376"}, DocDriversLicense, "CA, US", "Tracy, CA, US"},
		{"printed one line", provider.DocumentData{Address: "123 Main St, Salt Lake City, UT 84101-1234"}, DocDriversLicense, "UT, US", "Salt Lake City, UT, US"},
		{"no comma", provider.DocumentData{Address: "123 Main St\nNEW YORK NY 10001"}, DocDriversLicense, "NY, US", "New York, NY, US"},
		{"state, no city", provider.DocumentData{State: "TX"}, DocDriversLicense, "TX, US", ""},
		{"no state", provider.DocumentData{Address: "1 Somewhere Road"}, DocDriversLicense, "", ""},
		{"non-US address, country unknown", provider.DocumentData{Address: "A/E 1 Housing Board\nColony Pithampur\nDHAR, MP"}, DocDriversLicense, "", ""},
		{"non-US country", provider.DocumentData{City: "Dhar", State: "MP", IssuingCountry: "IND"}, DocDriversLicense, "", ""},
		{"US country, no ZIP", provider.DocumentData{Address: "123 Main St\nTRACY, CA", IssuingCountry: "USA"}, DocDriversLicense, "CA, US", "Tracy, CA, US"},
		{"trailing dot", provider.DocumentData{City: "Tracy.", State: "CA"}, DocDriversLicense, "CA, US", "Tracy, CA, US"},
		{"passport never", provider.DocumentData{City: "Tracy", State: "CA"}, DocPassport, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			state, city := locationClaims(&tc.doc, tc.docType)
			if state != tc.wantState || city != tc.wantCity {
				t.Fatalf("got (%q, %q), want (%q, %q)", state, city, tc.wantState, tc.wantCity)
			}
		})
	}
}

func TestUnreadableField(t *testing.T) {
	tests := []struct {
		change func(*provider.DocumentData)
		want   string
	}{
		{func(d *provider.DocumentData) { d.DocumentType = "" }, "whole document"},
		{func(d *provider.DocumentData) { d.IDNumber = "" }, "document number"},
		{func(d *provider.DocumentData) { d.Expiry = "soon" }, "expiry date"},
		{func(d *provider.DocumentData) { d.DOB = "" }, "birth date"},
	}
	for _, tc := range tests {
		doc := testLicense()
		tc.change(&doc)
		if got := unreadableField(&doc); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

// A photo in which no ID was found is unreadable, so it can be taken again,
// not refused as the wrong kind of ID.
func TestNoDocumentFoundIsUnreadable(t *testing.T) {
	if _, code := checkDocument(&provider.DocumentData{}, time.Now()); code != CodeDocUnreadable {
		t.Errorf("got %q, want %q", code, CodeDocUnreadable)
	}
}

func TestFaceNearMiss(t *testing.T) {
	tests := []struct {
		score float64
		want  bool
	}{
		{0.55, false}, // passed, not a miss
		{0.54, true},
		{0.45, true},
		{0.44, false}, // too far below: fails at once
		{0, false},    // no face found
	}
	for _, tc := range tests {
		if got := faceNearMiss(tc.score, 0.55); got != tc.want {
			t.Errorf("faceNearMiss(%v, 0.55) = %v, want %v", tc.score, got, tc.want)
		}
	}
}

// Only for testing from outside the US: a foreign license is accepted, with no location.
func TestNonUSLicensesWhenAllowed(t *testing.T) {
	saved := config.Get().AllowNonUSLicenses
	config.Get().AllowNonUSLicenses = true
	t.Cleanup(func() { config.Get().AllowNonUSLicenses = saved })

	doc := validDL()
	doc.IssuingCountry, doc.Region, doc.Address = "IND", "MP", "A/E 1 Housing Board\nDHAR, MP"
	checked, code := checkDocument(&doc, ruleDay)
	if code != "" || checked.Type != DocDriversLicense || checked.Region != "IND" {
		t.Fatalf("got %+v, %q", checked, code)
	}
	if state, city := locationClaims(&doc, checked.Type); state != "" || city != "" {
		t.Fatalf("claims = (%q, %q), want none", state, city)
	}
}
