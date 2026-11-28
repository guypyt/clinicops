-- +goose Up

CREATE TABLE sessions (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    staff_id BIGINT NOT NULL,
    token_hash BYTEA NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    ip_address INET,
    user_agent TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT sessions_staff_id_fkey
        FOREIGN KEY (staff_id)
        REFERENCES staff (id)
        ON DELETE RESTRICT,

    CONSTRAINT sessions_token_hash_unique
        UNIQUE (token_hash),

    CONSTRAINT sessions_token_hash_sha256_len
        CHECK (octet_length(token_hash) = 32),

    CONSTRAINT sessions_expires_after_created
        CHECK (expires_at > created_at),

    CONSTRAINT sessions_revoked_not_before_created
        CHECK (revoked_at >= created_at),

    CONSTRAINT sessions_user_agent_non_empty
        CHECK (btrim(user_agent) <> '')
);

CREATE INDEX sessions_staff_id_idx
    ON sessions (staff_id);

GRANT SELECT, INSERT, UPDATE
ON TABLE sessions
TO clinicops_app;

-- +goose Down

DROP TABLE sessions;
