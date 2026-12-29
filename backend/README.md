# User Authentication — Identity Verification API

A Go backend for biometric identity verification. Users complete a liveness check, upload an ID document, and the service confirms the face on the document matches the liveness selfie.

## How It Works

```
1. Create liveness session  →  needs the user's biometric consent; provider returns a session token
2. Client completes liveness check (selfie capture handled by provider SDK)
3. Poll for liveness result  →  face image kept only if live, only until the decision
4. Upload ID document        →  OCR, ID rules (type, expiry, 18+), duplicate checks, face match
5. Verified                  →  users.id_verified + state/city claims; images deleted at once
6. Optional: store chosen details, encrypted (never the address or document number)
```

A user must be verified to like posts (social-api checks `users.id_verified` and its expiry).

### Rules

- Accepted IDs: US driver's license, US state ID, passport (any country). 18 or older. Not expired. A license with no country read counts as US only if it names a US state or ZIP code. `ALLOW_NON_US_LICENSES=on` accepts licenses from other countries, with no state or city claims, for testing outside the US; never turn it on in production. There, list the testers in `NON_US_LICENSE_TESTERS` instead (see [Testers outside the US](#testers-outside-the-us)). The app sends the ID the user chose (`documentType`); a photo of a different ID is refused with `DOC_WRONG_TYPE` and may be retaken within the 3-photo limit.
- One ID and one face per account (blind index of type + issuer + number; face search).
- At most 5 sessions per user per 24 hours (`VERIFICATION_ATTEMPTS_PER_DAY`; 0 means no limit).
- The selfie must match the ID photo with a similarity of at least 0.55 (`FACE_MATCH_THRESHOLD`, between 0 and 1). A score up to 0.10 below the cutoff is a near miss: the user may take the ID photo again (`FACE_RETAKE`), within the 3-photo limit. Lower scores fail.
- Up to 3 photos of the ID per session: an unreadable one returns `DOC_RETAKE` and keeps the selfie; the 3rd ends the session with `DOC_UNREADABLE`.
- Face templates are deleted 1 year after the user's last sign-in or verification, and when the account no longer exists. This runs hourly only with `FACE_TEMPLATE_CLEANUP=on`: set it only where this database and the face list (`AZURE_FACE_LIST_ID`) belong to the same environment, because every template whose user this database doesn't have is deleted. Never share a face list between environments.
- Everything captured lasts 15 minutes at most (`CaptureLimit`), plus the time until the next clean-up:
  - The ID must be sent within 15 minutes of the passed selfie. After that the session ends with `SESSION_EXPIRED`, the selfie is deleted at Azure, and the user starts again, which counts as another session. A session with no selfie ends the same way, 15 minutes after it started.
  - The selfie is never stored here. Azure keeps it with its liveness session; `POST /api/documents` reads it into memory, compares it with the ID, and deletes the session at Azure once decided. Azure would keep it for 48 hours. The clean-up ends abandoned sessions and retries a delete that failed. `provider_session_id` is empty once the selfie is gone.
  - The app sends an empty `saveDetails` with the ID, so no text read from it is stored. Older apps list the details the user chose there; only those are stored, encrypted. An app that doesn't send `saveDetails` can save them for 15 minutes after the ID was read, then the text is deleted (`DETAILS_EXPIRED`).
  - The clean-up, `POST /internal/retention`, deletes what was abandoned. Cloud Scheduler calls it every 7 minutes, so it is gone after about 23 minutes at the latest. The schedule was set up with `deploy/setup-retention-schedule.sh`. It also runs when the service starts and every 7 minutes while it is awake.
- Biometric consent (`app/services/consent/<version>.txt`, current `2027-03`; `2026-12`, `2027-01` and `2027-02` are still accepted from older apps) is stored in
  `biometric_consents` before any capture. `DELETE /api/sessions/consent` withdraws it and deletes
  the face template.
- Retention: face images, raw provider answers and ID text are never stored, or are deleted at the decision, and never
  kept past the limit above. `public.purge_identity_data()` (officials-infra 0008) is a second,
  24-hour clean-up inside the database, for where pg_cron is on; production does not have it on yet.

### Testers outside the US

Production accepts US driver's licenses only. To let a tester verify with one from another country (an Indian
driving licence, say), add their user ID to `NON_US_LICENSE_TESTERS`. Every other rule still applies to them, and
everyone else stays US-only. Aadhaar and PAN cards are not accepted. A passport from any country needs no setting.

The list is a setting of the Cloud Run service, not of this repository, and deploys keep it. This command replaces
the whole list, so name every tester, separated by spaces:

```bash
gcloud run services update identity-service --project causal-scarab-465420-n2 --region us-central1 \
  --update-env-vars "NON_US_LICENSE_TESTERS=<user-id> <user-id>"
```

To end testing, use `--remove-env-vars NON_US_LICENSE_TESTERS`. Testers stay verified until their ID expires.

### Error codes

Errors are `{"success": false, "error": {"code": "...", "description": "..."}}`. Codes the app acts on:

| Code | Status | When |
|------|--------|------|
| `BIOMETRIC_CONSENT_REQUIRED` | 400 | `POST /api/sessions` without `{"biometricConsent":{"accepted":true,"policyVersion":"2027-03"}}` |
| `ALREADY_VERIFIED` | 409 | the user is verified and it hasn't expired |
| `TOO_MANY_ATTEMPTS` | 429 | more sessions in 24 hours than `VERIFICATION_ATTEMPTS_PER_DAY` |
| `LIVENESS_REQUIRED` | 400 | a document before a passed liveness check |
| `SESSION_EXPIRED` | 410 | the ID came more than 15 minutes after the selfie; start a new session |
| `DOC_UNSUPPORTED` | 422 | not one of the accepted IDs |
| `DOC_RETAKE` | 422 | the photo couldn't be read; take another in the same session |
| `DOC_UNREADABLE` | 422 | the last allowed photo couldn't be read; the session ends |
| `DOC_EXPIRED` | 422 | the ID has expired |
| `UNDER_18` | 422 | younger than 18 |
| `FACE_MISMATCH` | 422 | the selfie doesn't match the ID photo |
| `DUPLICATE_IDENTITY` | 409 | the ID or face already verified another account |
| `DETAILS_EXPIRED` | 410 | storing details more than 15 minutes after the ID was read |

## API Endpoints

| Method | Path | Description |
|--------|------|-------------|
| `POST` | `/api/sessions` | Create a liveness session (body: biometric consent) |
| `DELETE` | `/api/sessions/consent` | Withdraw biometric consent and delete the face template; stays verified. Older apps only |
| `GET` | `/api/sessions/details` | What is verified and kept about the caller; names saved details, never their values |
| `DELETE` | `/api/sessions/data` | Delete everything the ID check kept (face template, state, city, saved details, document code); the user is no longer verified. Needs officials-infra 0012 |
| `DELETE` | `/api/sessions/details` | Delete the saved details |
| `GET` | `/api/sessions/:sessionId/result` | Poll liveness result |
| `POST` | `/api/documents` | Upload ID document (OCR, ID rules, face match, decision) |
| `POST` | `/api/sessions/:sessionId/consent` | Optionally store chosen details, encrypted |

## Providers

Set `PROVIDER` in `.env` to select a backend:

| Value | Face / Liveness | Document OCR |
|-------|----------------|--------------|
| `aws` (default) | AWS Rekognition | AWS Textract |
| `azure` | Azure Face API | Azure Document Intelligence |
| `hybrid` | AWS Rekognition | Azure Document Intelligence |

## Prerequisites

- Go 1.24+
- PostgreSQL 14+
- AWS account (for `aws` or `hybrid` provider)
- Azure account (for `azure` or `hybrid` provider)

## Setup

```bash
# 1. Clone and enter the backend directory
cd backend

# 2. Copy and fill in environment variables
cp .env.sample .env

# 3. Create the database
psql -U postgres -c "CREATE DATABASE identification;"

# 4. Apply the schema
psql -U postgres -d identification -f design/schema.sql

# 5. Install dependencies
go mod download

# 6. Run
go run ./cmd/api
```

The server starts on `http://localhost:8080` by default.

## Environment Variables

See [`.env.sample`](.env.sample) for the full list. Key variables:

| Variable | Required | Description |
|----------|----------|-------------|
| `PROVIDER` | No | `aws` / `azure` / `hybrid` (default: `aws`) |
| `PORT` | No | HTTP port (default: `8080`) |
| `DATABASE_URL` | No* | Full postgres DSN — overrides `DB_*` vars |
| `DB_HOST` / `DB_PORT` / `DB_USER` / `DB_PASSWORD` / `DB_NAME` | No* | Individual DB connection params |
| `HMAC_SECRET` | Yes | Random secret for identity blind index |
| `ENCRYPTION_KEY` | Yes | 64 hex chars (32 bytes) for AES-256-GCM |
| `AWS_REGION` | aws/hybrid | AWS region (default: `us-east-1`) |
| `REKOGNITION_COLLECTION_ID` | aws/hybrid | Rekognition face collection name |
| `AZURE_FACE_ENDPOINT` / `AZURE_FACE_KEY` | azure/hybrid | Azure Face API credentials |
| `AZURE_DOCUMENT_ENDPOINT` / `AZURE_DOCUMENT_KEY` | azure/hybrid | Azure Document Intelligence credentials |

*Either `DATABASE_URL` or the individual `DB_*` vars must be set.

## Project Structure

```
backend/
├── cmd/api/            # Entry point
├── app/
│   ├── endpoints/      # HTTP handlers
│   ├── services/       # Business logic
│   ├── repositories/   # Database access
│   └── models/         # Domain models
├── lib/
│   ├── aws/            # AWS Rekognition + Textract client
│   ├── azure/          # Azure Face + Document Intelligence client
│   ├── provider/       # IdentityProvider interface + shared types
│   ├── db/             # Database connection
│   └── web/            # HTTP utilities and middleware
├── config/             # Environment-based configuration
├── routes/v1/          # Route registration
└── design/
    └── schema.sql      # PostgreSQL schema
```

## Database Schema

| Table | Purpose |
|-------|---------|
| `users` | User accounts |
| `verification_sessions` | One session per verification attempt |
| `biometric_checks` | Individual checks: liveness, doc_scan, face_match |
| `identity_hashes` | One-way HMAC hashes for identity deduplication |
| `consent_records` | User consent per data field |
| `verified_data` | AES-256-GCM encrypted verified identity fields |
| `audit_logs` | Append-only action log |

## Security Notes

- Identity fields (name, DOB) are never stored in plaintext — only HMAC-SHA256 blind indexes for dedup
- Verified data is encrypted at rest with AES-256-GCM (`ENCRYPTION_KEY`)
- Reference images are stored as base64 data URLs in the `biometric_checks` table
- Face comparison thresholds: AWS 80% similarity / Azure `FACE_MATCH_THRESHOLD` confidence (default 0.55)
