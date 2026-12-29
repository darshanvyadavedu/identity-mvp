package provider

import (
	"context"
	"errors"
)

// ErrSessionGone is a liveness session the provider no longer has.
var ErrSessionGone = errors.New("liveness session is gone")

// FaceProvider handles liveness checks and all face operations.
// Implemented by the AWS and Azure providers.
type FaceProvider interface {
	// CreateLivenessSession starts a liveness session and returns the tokens
	// the frontend SDK needs to run the check.
	CreateLivenessSession(ctx context.Context, userID string) (*CreateSessionResult, error)

	// GetLivenessResult polls the provider for the outcome of a session.
	// Returns Complete=false while the session is still in progress.
	GetLivenessResult(ctx context.Context, providerSessionID string) (*LivenessResult, error)

	// DeleteLivenessSession deletes what the provider holds of a session, the selfie
	// included. A session it no longer has is not an error.
	DeleteLivenessSession(ctx context.Context, providerSessionID string) error

	// CompareFaces compares a selfie (ref) against a document face image.
	CompareFaces(ctx context.Context, refBytes, docBytes []byte) (*CompareFacesResult, error)

	// SearchFacesByImage searches a collection/list for a biometric duplicate.
	SearchFacesByImage(ctx context.Context, imgBytes []byte, collectionID string) (*SearchFacesResult, error)

	// IndexFace enrolls a face in the collection/list and returns the provider face ID.
	IndexFace(ctx context.Context, imgBytes []byte, collectionID, userID string) (string, error)

	// DeleteFace removes a face from the collection/list.
	DeleteFace(ctx context.Context, collectionID, faceID string) error

	// ListFaces returns every face enrolled in the collection/list, with the user
	// each was enrolled for.
	ListFaces(ctx context.Context, collectionID string) ([]StoredFace, error)

	// EnsureResources creates provider-specific resources (face collections,
	// face lists, etc.) on first use. Implementations must be idempotent.
	EnsureResources(ctx context.Context) error
}

// DocumentProvider handles document OCR and structured field extraction.
// Implemented by AWS, Azure, and EasyOCR providers.
type DocumentProvider interface {
	// AnalyzeID extracts structured identity fields from an ID document image.
	AnalyzeID(ctx context.Context, imgBytes []byte) (*DocumentData, []byte, error)
}

// IdentityProvider combines FaceProvider and DocumentProvider for providers
// that support both (AWS, Azure). Prefer the narrower interfaces in service code.
type IdentityProvider interface {
	FaceProvider
	DocumentProvider
}

// ── Result types ──────────────────────────────────────────────────────────────

type CreateSessionResult struct {
	ProviderSessionID string
	AuthToken         string // Azure only; empty for AWS
}

type LivenessResult struct {
	Complete       bool    // false = session still in progress
	ProviderStatus string  // raw status string from the provider
	Verdict        string  // "live" | "failed"
	Confidence     float64 // 0–100
	ReferenceImage string  // data URL; never stored
	ReferenceBytes []byte  // raw JPEG for face comparison
	RawResponse    []byte
}

type CompareFacesResult struct {
	Similarity  float64
	Threshold   float64 // the similarity (0–100) needed to pass
	Passed      bool
	RawResponse []byte
}

type SearchFacesResult struct {
	Found         bool
	FaceID        string
	MatchedUserID string
}

// DocumentData holds structured fields extracted from an identity document.
type DocumentData struct {
	FirstName      string `json:"firstName,omitempty"`
	LastName       string `json:"lastName,omitempty"`
	DOB            string `json:"dob,omitempty"`
	IDNumber       string `json:"idNumber,omitempty"`
	Expiry         string `json:"expiry,omitempty"`
	IssuingCountry string `json:"issuingCountry,omitempty"`
	Address        string `json:"address,omitempty"`
	DocumentType   string `json:"documentType,omitempty"`
	// Issuing state or region, e.g. "CA". From the document, not the address.
	Region string `json:"region,omitempty"`
	// Address parts, when the provider separates them. The full Address is never stored.
	City       string `json:"city,omitempty"`
	State      string `json:"state,omitempty"`
	PostalCode string `json:"postalCode,omitempty"`
}

// StoredFace is a face template enrolled for duplicate checks.
type StoredFace struct {
	FaceID string
	UserID string
}
