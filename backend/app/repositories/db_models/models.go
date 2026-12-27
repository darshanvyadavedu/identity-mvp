package db_models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func setUUID(id *string) {
	if *id == "" {
		*id = uuid.NewString()
	}
}

// ── User ──────────────────────────────────────────────────────────────────────

// User mirrors public.users, which oauth-service owns. user_id is the "id" claim in the
// app token and user:<id> in OpenFGA.
type User struct {
	UserID         string  `gorm:"primaryKey;column:user_id"`
	Email          string  `gorm:"column:email;not null"`
	CustomUsername *string `gorm:"column:custom_username"`
	IDVerified     bool    `gorm:"column:id_verified;default:false"`
	// When the ID check passed, and until when it counts (the document's expiry).
	IDVerifiedAt            *time.Time `gorm:"column:id_verified_at"`
	IDVerificationExpiresAt *time.Time `gorm:"column:id_verification_expires_at"`
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

// ── VerificationSession ───────────────────────────────────────────────────────

type VerificationSession struct {
	SessionID         string  `gorm:"primaryKey;column:session_id"`
	UserID            string  `gorm:"column:user_id;not null;index"`
	ModuleType        string  `gorm:"column:module_type;default:ID"`
	Status            string  `gorm:"column:status;default:pending"`
	DecisionStatus    string  `gorm:"column:decision_status;default:pending"`
	Provider          string  `gorm:"column:provider"`
	ProviderSessionID string  `gorm:"column:provider_session_id"`
	DocumentType      *string `gorm:"column:document_type"`
	FailureReason     *string `gorm:"column:failure_reason"`
	ConsentID         *string `gorm:"column:consent_id"`
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func (s *VerificationSession) BeforeCreate(_ *gorm.DB) error {
	setUUID(&s.SessionID)
	return nil
}

// ── BiometricCheck ────────────────────────────────────────────────────────────

type BiometricCheck struct {
	CheckID        string  `gorm:"primaryKey;column:check_id"`
	SessionID      string  `gorm:"column:session_id;not null;index"`
	UserID         string  `gorm:"column:user_id;not null;index"`
	EntityType     string  `gorm:"column:entity_type;not null"`
	Status         string  `gorm:"column:status;default:pending"`
	AttemptNumber  int     `gorm:"column:attempt_number;default:1"`
	EntityValue    []byte  `gorm:"column:entity_value;type:jsonb"`
	ReferenceImage *string `gorm:"column:reference_image;type:text"`
	RawResponse    []byte  `gorm:"column:raw_response;type:jsonb"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (b *BiometricCheck) BeforeCreate(_ *gorm.DB) error {
	setUUID(&b.CheckID)
	return nil
}

// ── IdentityHash ──────────────────────────────────────────────────────────────

type IdentityHash struct {
	HashID     string `gorm:"primaryKey;column:hash_id"`
	UserID     string `gorm:"column:user_id;not null;index"`
	FieldName  string `gorm:"column:field_name;not null"`
	HashValue  string `gorm:"column:hash_value;not null"`
	BlindIndex string `gorm:"column:blind_index"`
	HashAlgo   string `gorm:"column:hash_algo;not null"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (h *IdentityHash) BeforeCreate(_ *gorm.DB) error {
	setUUID(&h.HashID)
	return nil
}

// ── ConsentRecord ─────────────────────────────────────────────────────────────

type ConsentRecord struct {
	ConsentID string `gorm:"primaryKey;column:consent_id"`
	UserID    string `gorm:"column:user_id;index"`
	SessionID string `gorm:"column:session_id;index"`
	FieldName string `gorm:"column:field_name"`
	Consented bool   `gorm:"column:consented"`
	HashValue string `gorm:"column:hash_value"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (c *ConsentRecord) BeforeCreate(_ *gorm.DB) error {
	setUUID(&c.ConsentID)
	return nil
}

// ── VerifiedData ──────────────────────────────────────────────────────────────

type VerifiedData struct {
	DataID         string `gorm:"primaryKey;column:data_id"`
	UserID         string `gorm:"column:user_id;index"`
	SessionID      string `gorm:"column:session_id;index"`
	ConsentID      string `gorm:"column:consent_id"`
	FieldName      string `gorm:"column:field_name"`
	EncryptedValue string `gorm:"column:encrypted_value;type:text"`
	EncryptionIV   string `gorm:"column:encryption_iv"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (v *VerifiedData) BeforeCreate(_ *gorm.DB) error {
	setUUID(&v.DataID)
	return nil
}

// ── AuditLog ──────────────────────────────────────────────────────────────────

type AuditLog struct {
	LogID     string `gorm:"primaryKey;column:log_id"`
	UserID    string `gorm:"column:user_id;index"`
	Action    string `gorm:"column:action;not null"`
	SessionID string `gorm:"column:session_id;index"`
	Details   []byte `gorm:"column:details;type:jsonb"`
	CreatedAt time.Time
}

func (a *AuditLog) BeforeCreate(_ *gorm.DB) error {
	setUUID(&a.LogID)
	return nil
}

// ── BiometricConsent ──────────────────────────────────────────────────────────

// BiometricConsent is the written release a user gives before any face or ID capture.
type BiometricConsent struct {
	ConsentID       string     `gorm:"primaryKey;column:consent_id"`
	UserID          string     `gorm:"column:user_id;not null;index"`
	PolicyVersion   string     `gorm:"column:policy_version;not null"`
	ConsentTextHash string     `gorm:"column:consent_text_hash;not null"`
	ClientIP        *string    `gorm:"column:client_ip"`
	ProviderFaceID  *string    `gorm:"column:provider_face_id"`
	ConsentedAt     time.Time  `gorm:"column:consented_at;autoCreateTime"`
	RevokedAt       *time.Time `gorm:"column:revoked_at"`
}

func (c *BiometricConsent) BeforeCreate(_ *gorm.DB) error {
	setUUID(&c.ConsentID)
	return nil
}

// ── UserClaim ─────────────────────────────────────────────────────────────────

// UserClaim mirrors public.user_claims: a verified fact about a user, e.g. state = "CA, US".
type UserClaim struct {
	ClaimID    string     `gorm:"primaryKey;column:claim_id"`
	UserID     string     `gorm:"column:user_id;not null"`
	ClaimType  string     `gorm:"column:claim_type;not null"`
	ClaimValue string     `gorm:"column:claim_value;not null"`
	Status     string     `gorm:"column:status;not null"`
	ExpiresAt  *time.Time `gorm:"column:expires_at"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (c *UserClaim) BeforeCreate(_ *gorm.DB) error {
	setUUID(&c.ClaimID)
	return nil
}
