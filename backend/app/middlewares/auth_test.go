package middlewares

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func token(t *testing.T, m jwt.SigningMethod, key any, id string, exp time.Time) string {
	s, err := jwt.NewWithClaims(m, jwt.MapClaims{"sub": "a@b.c", "id": id, "exp": exp.Unix()}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestVerify(t *testing.T) {
	const secret, id = "s3cret", "0b8f7f5e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"
	hour := time.Now().Add(time.Hour)
	if gotID, email, err := verify(token(t, jwt.SigningMethodHS256, []byte(secret), id, hour), secret); err != nil || gotID != id || email != "a@b.c" {
		t.Fatalf("good token: %q %q %v", gotID, email, err)
	}
	for name, tok := range map[string]string{
		"wrong key": token(t, jwt.SigningMethodHS256, []byte("other"), id, hour),
		"expired":   token(t, jwt.SigningMethodHS256, []byte(secret), id, time.Now().Add(-time.Hour)),
		"unsigned":  token(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, id, hour),
		"not uuid":  token(t, jwt.SigningMethodHS256, []byte(secret), "x", hour),
	} {
		if _, _, err := verify(tok, secret); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, _, err := verify(token(t, jwt.SigningMethodHS256, []byte(""), id, hour), ""); err == nil {
		t.Error("empty secret: accepted")
	}
}
