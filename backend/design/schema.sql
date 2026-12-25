-- PostgreSQL Schema for identification database
-- Generated: 2026-04-14
-- Database: identification (postgresql://localhost:5432/identification)

-- =============================================================================
-- EXTENSIONS
-- =============================================================================

CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public;


-- =============================================================================
-- TABLES
-- =============================================================================

CREATE TABLE public.users (
    user_id          uuid DEFAULT gen_random_uuid() NOT NULL,
    custom_username  character varying(100)         NOT NULL,
    username_hash    character varying(255)         NOT NULL,
    password_hash    character varying(255)         NOT NULL,
    email            character varying(255)         NOT NULL,
    id_verified      boolean                        DEFAULT false,
    created_at       timestamp with time zone       DEFAULT now(),
    updated_at       timestamp with time zone       DEFAULT now()
);

CREATE TABLE public.verification_sessions (
    session_id           uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id              uuid                           NOT NULL,
    module_type          character varying(50)          DEFAULT 'ID',
    status               character varying(50)          DEFAULT 'pending',
    decision_status      character varying(50)          DEFAULT 'pending',
    provider             character varying(50),
    provider_session_id  character varying(255),
    created_at           timestamp with time zone       DEFAULT now(),
    updated_at           timestamp with time zone       DEFAULT now()
);

CREATE TABLE public.biometric_checks (
    check_id        uuid DEFAULT gen_random_uuid() NOT NULL,
    session_id      uuid                           NOT NULL,
    user_id         uuid                           NOT NULL,
    entity_type     character varying(50)          NOT NULL,
    status          character varying(50)          DEFAULT 'pending',
    attempt_number  integer                        DEFAULT 1,
    entity_value    jsonb,
    reference_image text,
    raw_response    jsonb,
    created_at      timestamp with time zone       DEFAULT now(),
    updated_at      timestamp with time zone       DEFAULT now()
);

CREATE TABLE public.identity_hashes (
    hash_id     uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id     uuid                           NOT NULL,
    field_name  character varying(50)          NOT NULL,
    hash_value  character varying(255)         NOT NULL,  -- HMAC(value, userID+":"+secret), user-specific
    blind_index character varying(255),                   -- HMAC(value, secret), global dedup only
    hash_algo   character varying(50)          NOT NULL,
    created_at  timestamp with time zone       DEFAULT now(),
    updated_at  timestamp with time zone       DEFAULT now()
);

CREATE TABLE public.consent_records (
    consent_id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id    uuid,
    session_id uuid,
    field_name  character varying(100),
    consented   boolean,
    hash_value  text,
    created_at  timestamp with time zone       DEFAULT now(),
    updated_at  timestamp with time zone       DEFAULT now()
);

CREATE TABLE public.verified_data (
    data_id         uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id         uuid,
    session_id      uuid,
    consent_id      uuid,
    field_name      character varying(100),
    encrypted_value text,
    encryption_iv   character varying(255),
    created_at      timestamp with time zone       DEFAULT now(),
    updated_at      timestamp with time zone       DEFAULT now()
);

CREATE TABLE public.audit_logs (
    log_id     uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id    uuid,
    action     character varying(255)         NOT NULL,
    session_id uuid,
    details    jsonb,
    created_at timestamp with time zone       DEFAULT now()
);


-- =============================================================================
-- PRIMARY KEYS & UNIQUE CONSTRAINTS
-- =============================================================================

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (user_id);
ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_custom_username_key UNIQUE (custom_username);

ALTER TABLE ONLY public.verification_sessions
    ADD CONSTRAINT verification_sessions_pkey PRIMARY KEY (session_id);

ALTER TABLE ONLY public.biometric_checks
    ADD CONSTRAINT biometric_checks_pkey PRIMARY KEY (check_id);


ALTER TABLE ONLY public.identity_hashes
    ADD CONSTRAINT identity_hashes_pkey PRIMARY KEY (hash_id);
ALTER TABLE ONLY public.identity_hashes
    ADD CONSTRAINT identity_hashes_field_name_hash_value_key UNIQUE (field_name, hash_value);

ALTER TABLE ONLY public.consent_records
    ADD CONSTRAINT consent_records_pkey PRIMARY KEY (consent_id);

ALTER TABLE ONLY public.verified_data
    ADD CONSTRAINT verified_data_pkey PRIMARY KEY (data_id);

ALTER TABLE ONLY public.audit_logs
    ADD CONSTRAINT audit_logs_pkey PRIMARY KEY (log_id);


-- =============================================================================
-- INDEXES
-- =============================================================================

CREATE INDEX idx_sessions_user_id  ON public.verification_sessions USING btree (user_id);
CREATE INDEX idx_sessions_status   ON public.verification_sessions USING btree (status);
CREATE INDEX idx_checks_user_id    ON public.biometric_checks      USING btree (user_id);
CREATE INDEX idx_ihashes_lookup    ON public.identity_hashes        USING btree (field_name, hash_value);
CREATE INDEX idx_ihashes_blind     ON public.identity_hashes        USING btree (field_name, blind_index);


-- =============================================================================
-- FOREIGN KEYS
-- =============================================================================

-- verification_sessions → users
ALTER TABLE ONLY public.verification_sessions
    ADD CONSTRAINT verification_sessions_user_id_fkey
    FOREIGN KEY (user_id) REFERENCES public.users(user_id) ON DELETE CASCADE;

-- biometric_checks → verification_sessions, users
ALTER TABLE ONLY public.biometric_checks
    ADD CONSTRAINT biometric_checks_session_id_fkey
    FOREIGN KEY (session_id) REFERENCES public.verification_sessions(session_id) ON DELETE CASCADE;
ALTER TABLE ONLY public.biometric_checks
    ADD CONSTRAINT biometric_checks_user_id_fkey
    FOREIGN KEY (user_id) REFERENCES public.users(user_id) ON DELETE CASCADE;


-- identity_hashes → users
ALTER TABLE ONLY public.identity_hashes
    ADD CONSTRAINT identity_hashes_user_id_fkey
    FOREIGN KEY (user_id) REFERENCES public.users(user_id) ON DELETE CASCADE;

-- consent_records → users, verification_sessions
ALTER TABLE ONLY public.consent_records
    ADD CONSTRAINT consent_records_user_id_fkey
    FOREIGN KEY (user_id) REFERENCES public.users(user_id) ON DELETE CASCADE;
ALTER TABLE ONLY public.consent_records
    ADD CONSTRAINT consent_records_session_id_fkey
    FOREIGN KEY (session_id) REFERENCES public.verification_sessions(session_id) ON DELETE CASCADE;

-- verified_data → users, verification_sessions, consent_records
ALTER TABLE ONLY public.verified_data
    ADD CONSTRAINT verified_data_user_id_fkey
    FOREIGN KEY (user_id) REFERENCES public.users(user_id) ON DELETE CASCADE;
ALTER TABLE ONLY public.verified_data
    ADD CONSTRAINT verified_data_session_id_fkey
    FOREIGN KEY (session_id) REFERENCES public.verification_sessions(session_id) ON DELETE CASCADE;
ALTER TABLE ONLY public.verified_data
    ADD CONSTRAINT verified_data_consent_id_fkey
    FOREIGN KEY (consent_id) REFERENCES public.consent_records(consent_id) ON DELETE CASCADE;


-- =============================================================================
-- PROFESSION VERIFICATION (migration 001)
-- Apply via: backend/design/migrations/001_profession_verification.sql
-- =============================================================================

CREATE TABLE public.profession_verifications (
    verification_id   uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id           uuid                           NOT NULL,
    profession_type   character varying(50)          NOT NULL,  -- corporate|freelance|regulated
    profession_title  character varying(255),                   -- stored only when consent_store_data = true
    employer_name     character varying(255),                   -- stored only when consent_store_data = true
    status            character varying(50)          DEFAULT 'in_progress',
    confidence_score  integer                        DEFAULT 0,
    confidence_level  character varying(20)          DEFAULT 'none',
    consent_store_data boolean                       DEFAULT false,
    expires_at        timestamp with time zone,
    created_at        timestamp with time zone       DEFAULT now(),
    updated_at        timestamp with time zone       DEFAULT now()
);

-- Non-sensitive evidence metadata only; document bytes are never stored.
CREATE TABLE public.profession_evidence (
    evidence_id        uuid DEFAULT gen_random_uuid() NOT NULL,
    verification_id    uuid                           NOT NULL,
    user_id            uuid                           NOT NULL,
    method             character varying(50)          NOT NULL,  -- work_email|linkedin_oauth|document_upload|portfolio_social
    status             character varying(50)          DEFAULT 'pending',
    score_contribution integer                        DEFAULT 0,
    metadata           jsonb,
    email_otp_hash     character varying(255),   -- HMAC(otp, HMAC_SECRET); work_email only
    email_otp_expires  timestamp with time zone, -- OTP TTL; work_email only
    created_at         timestamp with time zone  DEFAULT now(),
    updated_at         timestamp with time zone  DEFAULT now()
);

ALTER TABLE ONLY public.profession_verifications
    ADD CONSTRAINT profession_verifications_pkey PRIMARY KEY (verification_id);

ALTER TABLE ONLY public.profession_evidence
    ADD CONSTRAINT profession_evidence_pkey PRIMARY KEY (evidence_id);

ALTER TABLE ONLY public.profession_evidence
    ADD CONSTRAINT profession_evidence_verification_method_key
    UNIQUE (verification_id, method);

CREATE INDEX idx_pverif_user_id  ON public.profession_verifications USING btree (user_id);
CREATE INDEX idx_pverif_status   ON public.profession_verifications USING btree (status);
CREATE INDEX idx_pevid_verif_id  ON public.profession_evidence      USING btree (verification_id);
CREATE INDEX idx_pevid_user_id   ON public.profession_evidence      USING btree (user_id);

ALTER TABLE ONLY public.profession_verifications
    ADD CONSTRAINT profession_verifications_user_id_fkey
    FOREIGN KEY (user_id) REFERENCES public.users(user_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.profession_evidence
    ADD CONSTRAINT profession_evidence_verification_id_fkey
    FOREIGN KEY (verification_id) REFERENCES public.profession_verifications(verification_id) ON DELETE CASCADE;

ALTER TABLE ONLY public.profession_evidence
    ADD CONSTRAINT profession_evidence_user_id_fkey
    FOREIGN KEY (user_id) REFERENCES public.users(user_id) ON DELETE CASCADE;

-- ── ID verification gate (mirrors officials-infra db/migrations/0008_id_verification.sql) ──
-- The deployed service uses the shared Supabase schema; officials-infra migrations are the
-- source of truth. This copy keeps a local database in step for development.

ALTER TABLE public.users
    ADD COLUMN IF NOT EXISTS id_verified_at             timestamptz,
    ADD COLUMN IF NOT EXISTS id_verification_expires_at timestamptz;

CREATE TABLE IF NOT EXISTS public.biometric_consents (
    consent_id        uuid         PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id           uuid         NOT NULL REFERENCES public.users(user_id) ON DELETE CASCADE,
    policy_version    varchar(20)  NOT NULL CHECK (policy_version <> ''),
    consent_text_hash varchar(64)  NOT NULL,
    client_ip         varchar(45),
    provider_face_id  varchar(255),
    consented_at      timestamptz  NOT NULL DEFAULT now(),
    revoked_at        timestamptz
);
CREATE INDEX IF NOT EXISTS idx_bconsents_user_id ON public.biometric_consents(user_id);

ALTER TABLE public.verification_sessions
    ADD COLUMN IF NOT EXISTS document_type  varchar(30),
    ADD COLUMN IF NOT EXISTS failure_reason varchar(50),
    ADD COLUMN IF NOT EXISTS consent_id     uuid REFERENCES public.biometric_consents(consent_id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_vsessions_user_created ON public.verification_sessions(user_id, created_at);

CREATE TABLE IF NOT EXISTS public.user_claims (
    claim_id    uuid         PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     uuid         NOT NULL REFERENCES public.users(user_id) ON DELETE CASCADE,
    claim_type  varchar(50)  NOT NULL,
    claim_value varchar(200) NOT NULL,
    status      varchar(20)  NOT NULL DEFAULT 'pending',
    expires_at  timestamptz,
    created_at  timestamptz  NOT NULL DEFAULT now(),
    updated_at  timestamptz  NOT NULL DEFAULT now(),
    UNIQUE (user_id, claim_type, claim_value)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_user_claims_one_city
    ON public.user_claims (user_id) WHERE claim_type = 'city' AND status = 'verified';
