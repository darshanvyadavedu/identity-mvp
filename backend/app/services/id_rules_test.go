package services

import (
	"testing"
	"time"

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
		{"passport card", func(d *provider.DocumentData) { d.DocumentType = "idDocument.passportCard" }, CodeDocUnsupported, ""},
		{"residence permit", func(d *provider.DocumentData) { d.DocumentType = "idDocument.residencePermit" }, CodeDocUnsupported, ""},
		{"unknown type", func(d *provider.DocumentData) { d.DocumentType = "" }, CodeDocUnsupported, ""},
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
