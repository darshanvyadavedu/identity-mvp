package config

import (
	"os"
	"strconv"
	"strings"
	"unicode"
)

// Provider identifies which biometric/document provider to use.
type Provider string

const (
	ProviderAWS     Provider = "aws"
	ProviderAzure   Provider = "azure"
	ProviderEasyOCR Provider = "easyocr"
)

// Config holds all application configuration loaded from environment variables.
type Config struct {
	// FaceProvider selects the liveness + face-matching backend (PROVIDER env var).
	Provider Provider

	// DocProvider selects the document OCR backend (DOC_PROVIDER env var).
	// Defaults to the same value as Provider when not set.
	DocProvider Provider

	Port string

	// Database
	DatabaseURL string
	DBHost      string
	DBPort      string
	DBUser      string
	DBPassword  string
	DBName      string
	DBSSLMode   string

	// Shared secrets
	HMACSecret    string
	EncryptionKey string

	// AWS
	AWSRegion               string
	RekognitionCollectionID string

	// Azure
	AzureFaceEndpoint string
	AzureFaceKey      string
	AzureDocEndpoint  string
	AzureDocKey       string
	AzureFaceListID   string

	// EasyOCR
	EasyOCRServiceURL string

	// SMTP — used by profession work-email OTP flow.
	// Leave SMTPHost empty to run in dev mode (OTP returned in API response).
	SMTPHost     string
	SMTPPort     string
	SMTPFrom     string
	SMTPUsername string
	SMTPPassword string

	// LinkedIn OAuth — used by profession LinkedIn verification.
	// Leave LinkedInClientID empty to disable the LinkedIn endpoint.
	LinkedInClientID     string
	LinkedInClientSecret string
	LinkedInRedirectURI  string

	// JWTSecret verifies the HS256 app tokens oauth-service issues. Required.
	JWTSecret string

	// AttemptsPerDay is how many verification sessions a user may start in 24 hours
	// (VERIFICATION_ATTEMPTS_PER_DAY). 0 means no limit.
	AttemptsPerDay int

	// FaceMatchThreshold is the lowest selfie-to-ID similarity, 0 to 1, that
	// passes. FACE_MATCH_THRESHOLD; default DefaultFaceMatchThreshold.
	FaceMatchThreshold float64

	// FaceTemplateCleanup lets the hourly job delete face templates of deleted or
	// long-inactive accounts. FACE_TEMPLATE_CLEANUP=on; off by default. Turn it on
	// only where this database and the face list belong together: the job deletes
	// every template whose user this database doesn't have.
	FaceTemplateCleanup bool

	// AllowNonUSLicenses accepts driver's licenses from outside the US, for testing
	// from another country. ALLOW_NON_US_LICENSES=on; off by default, and never on in
	// production: only US licenses are accepted there. Such a license gets no state
	// or city claims.
	AllowNonUSLicenses bool

	// NonUSLicenseTesters are the users whose driver's license may be from outside
	// the US, so testers abroad can verify in production. NON_US_LICENSE_TESTERS:
	// user IDs, separated by spaces or commas; none by default. The other rules
	// still apply, and such a license gets no state or city claims.
	NonUSLicenseTesters map[string]bool

	// GoogleCloudProject, when set, makes request logs link to Cloud Trace.
	GoogleCloudProject string
}

var cfg *Config

// Get returns the singleton Config, loading it on first call.
func Get() *Config {
	if cfg == nil {
		cfg = load()
	}
	return cfg
}

func load() *Config {
	faceProvider := Provider(getenv("PROVIDER", "aws"))
	return &Config{
		Provider:    faceProvider,
		DocProvider: Provider(getenv("DOC_PROVIDER", string(faceProvider))),
		Port:        getenv("PORT", "8080"),

		DatabaseURL: os.Getenv("DATABASE_URL"),
		DBHost:      getenv("DB_HOST", "localhost"),
		DBPort:      getenv("DB_PORT", "5432"),
		DBUser:      getenv("DB_USER", "postgres"),
		DBPassword:  os.Getenv("DB_PASSWORD"),
		DBName:      getenv("DB_NAME", "identification"),
		DBSSLMode:   getenv("DB_SSLMODE", "disable"),

		HMACSecret:    os.Getenv("HMAC_SECRET"),
		EncryptionKey: os.Getenv("ENCRYPTION_KEY"),

		AWSRegion:               getenv("AWS_REGION", "us-east-1"),
		RekognitionCollectionID: getenv("REKOGNITION_COLLECTION_ID", "identity-verification"),

		AzureFaceEndpoint: os.Getenv("AZURE_FACE_ENDPOINT"),
		AzureFaceKey:      os.Getenv("AZURE_FACE_KEY"),
		AzureDocEndpoint:  os.Getenv("AZURE_DOCUMENT_ENDPOINT"),
		AzureDocKey:       os.Getenv("AZURE_DOCUMENT_KEY"),
		AzureFaceListID:   getenv("AZURE_FACE_LIST_ID", "identity-verification"),

		EasyOCRServiceURL: getenv("EASYOCR_SERVICE_URL", "http://localhost:8090"),

		SMTPHost:     os.Getenv("SMTP_HOST"),
		SMTPPort:     getenv("SMTP_PORT", "587"),
		SMTPFrom:     os.Getenv("SMTP_FROM"),
		SMTPUsername: os.Getenv("SMTP_USERNAME"),
		SMTPPassword: os.Getenv("SMTP_PASSWORD"),

		LinkedInClientID:     os.Getenv("LINKEDIN_CLIENT_ID"),
		LinkedInClientSecret: os.Getenv("LINKEDIN_CLIENT_SECRET"),
		LinkedInRedirectURI:  os.Getenv("LINKEDIN_REDIRECT_URI"),

		JWTSecret:           os.Getenv("JWT_SECRET"),
		AttemptsPerDay:      getenvInt("VERIFICATION_ATTEMPTS_PER_DAY", DefaultAttemptsPerDay),
		FaceMatchThreshold:  getenvFraction("FACE_MATCH_THRESHOLD", DefaultFaceMatchThreshold),
		FaceTemplateCleanup: os.Getenv("FACE_TEMPLATE_CLEANUP") == "on",
		AllowNonUSLicenses:  os.Getenv("ALLOW_NON_US_LICENSES") == "on",
		NonUSLicenseTesters: userIDs(os.Getenv("NON_US_LICENSE_TESTERS")),
		GoogleCloudProject:  os.Getenv("GOOGLE_CLOUD_PROJECT"),
	}
}

// NonUSLicenseAllowed reports whether the user may verify with a driver's license
// from outside the US.
func (c *Config) NonUSLicenseAllowed(userID string) bool {
	return c.AllowNonUSLicenses || c.NonUSLicenseTesters[strings.ToLower(userID)]
}

// userIDs reads a list of user IDs separated by spaces or commas.
func userIDs(list string) map[string]bool {
	ids := map[string]bool{}
	for _, id := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		ids[strings.ToLower(id)] = true
	}
	return ids
}

// CollectionID returns the provider-specific face collection/list identifier.
func (c *Config) CollectionID() string {
	if c.Provider == ProviderAzure {
		return c.AzureFaceListID
	}
	return c.RekognitionCollectionID
}

// DefaultAttemptsPerDay is the daily limit on verification sessions when none is set.
const DefaultAttemptsPerDay = 5

// DefaultFaceMatchThreshold is the face-match cutoff when none is set.
const DefaultFaceMatchThreshold = 0.55

// getenvFraction reads a number above 0 and at most 1, or returns fallback.
func getenvFraction(key string, fallback float64) float64 {
	f, err := strconv.ParseFloat(os.Getenv(key), 64)
	if err != nil || f <= 0 || f > 1 {
		return fallback
	}
	return f
}

// getenvInt reads a whole number of 0 or more, or returns fallback.
func getenvInt(key string, fallback int) int {
	n, err := strconv.Atoi(os.Getenv(key))
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
