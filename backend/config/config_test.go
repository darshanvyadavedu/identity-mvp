package config

import "testing"

func TestNonUSLicenseTesters(t *testing.T) {
	const a, b, other = "0b9f6a52-0000-4000-8000-00000000000a", "0b9f6a52-0000-4000-8000-00000000000b", "someone-else"
	for _, list := range []string{a + " " + b, a + "," + b, " " + a + ",\n" + b + " ", "0B9F6A52-0000-4000-8000-00000000000A " + b} {
		t.Setenv("NON_US_LICENSE_TESTERS", list)
		c := load()
		if !c.NonUSLicenseAllowed(a) || !c.NonUSLicenseAllowed(b) || c.NonUSLicenseAllowed(other) || c.NonUSLicenseAllowed("") {
			t.Errorf("%q gave %v", list, c.NonUSLicenseTesters)
		}
	}
	t.Setenv("NON_US_LICENSE_TESTERS", "")
	if load().NonUSLicenseAllowed(a) {
		t.Error("allowed without a list")
	}
	t.Setenv("ALLOW_NON_US_LICENSES", "on")
	if !load().NonUSLicenseAllowed(other) {
		t.Error("ALLOW_NON_US_LICENSES no longer allows everyone")
	}
}
