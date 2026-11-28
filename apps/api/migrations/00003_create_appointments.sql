-- +goose Up

CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TABLE appointments (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    patient_id BIGINT NOT NULL,
    doctor_id BIGINT NOT NULL,
    starts_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL,
    status TEXT NOT NULL DEFAULT 'booked',
    notes TEXT,
    checked_in_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    cancelled_at TIMESTAMPTZ,
    cancel_reason TEXT,
    created_by BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT appointments_patient_id_fkey
        FOREIGN KEY (patient_id)
        REFERENCES patients (id)
        ON DELETE RESTRICT,

    CONSTRAINT appointments_doctor_id_fkey
        FOREIGN KEY (doctor_id)
        REFERENCES doctors (id)
        ON DELETE RESTRICT,

    CONSTRAINT appointments_created_by_fkey
        FOREIGN KEY (created_by)
        REFERENCES staff (id)
        ON DELETE RESTRICT,

    CONSTRAINT appointments_valid_time_range
        CHECK (ends_at > starts_at),

    CONSTRAINT appointments_status_valid
        CHECK (status IN ('booked', 'checked_in', 'completed', 'cancelled')),

    CONSTRAINT appointments_notes_non_empty
        CHECK (btrim(notes) <> ''),

    CONSTRAINT appointments_cancel_reason_non_empty
        CHECK (btrim(cancel_reason) <> ''),

    CONSTRAINT appointments_completed_not_before_checked_in
        CHECK (completed_at >= checked_in_at),

    CONSTRAINT appointments_cancelled_not_before_checked_in
        CHECK (cancelled_at >= checked_in_at),

    CONSTRAINT appointments_state_consistent
        CHECK (
            (
                status = 'booked'
                AND checked_in_at IS NULL
                AND completed_at IS NULL
                AND cancelled_at IS NULL
                AND cancel_reason IS NULL
            )
            OR (
                status = 'checked_in'
                AND checked_in_at IS NOT NULL
                AND completed_at IS NULL
                AND cancelled_at IS NULL
                AND cancel_reason IS NULL
            )
            OR (
                status = 'completed'
                AND checked_in_at IS NOT NULL
                AND completed_at IS NOT NULL
                AND cancelled_at IS NULL
                AND cancel_reason IS NULL
            )
            OR (
                status = 'cancelled'
                AND completed_at IS NULL
                AND cancelled_at IS NOT NULL
                AND cancel_reason IS NOT NULL
            )
        ),

    CONSTRAINT appointments_doctor_no_overlap
        EXCLUDE USING gist (
            doctor_id WITH =,
            tstzrange(starts_at, ends_at, '[)') WITH &&
        )
        WHERE (status <> 'cancelled'),

    CONSTRAINT appointments_patient_no_overlap
        EXCLUDE USING gist (
            patient_id WITH =,
            tstzrange(starts_at, ends_at, '[)') WITH &&
        )
        WHERE (status <> 'cancelled')
);

CREATE INDEX appointments_starts_at_idx
    ON appointments (starts_at);

CREATE INDEX appointments_doctor_id_starts_at_idx
    ON appointments (doctor_id, starts_at);

CREATE INDEX appointments_patient_id_starts_at_idx
    ON appointments (patient_id, starts_at);

CREATE TABLE appointment_audit_logs (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    appointment_id BIGINT NOT NULL,
    actor_staff_id BIGINT,
    action TEXT NOT NULL,
    before_state JSONB,
    after_state JSONB NOT NULL,
    reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT appointment_audit_logs_appointment_id_fkey
        FOREIGN KEY (appointment_id)
        REFERENCES appointments (id)
        ON DELETE RESTRICT,

    CONSTRAINT appointment_audit_logs_actor_staff_id_fkey
        FOREIGN KEY (actor_staff_id)
        REFERENCES staff (id)
        ON DELETE RESTRICT,

    CONSTRAINT appointment_audit_logs_action_valid
        CHECK (
            action IN (
                'created',
                'rescheduled',
                'checked_in',
                'completed',
                'cancelled'
            )
        ),

    CONSTRAINT appointment_audit_logs_before_state_json_object
        CHECK (jsonb_typeof(before_state) = 'object'),

    CONSTRAINT appointment_audit_logs_after_state_json_object
        CHECK (jsonb_typeof(after_state) = 'object'),

    CONSTRAINT appointment_audit_logs_snapshot_consistent
        CHECK (
            (
                action = 'created'
                AND before_state IS NULL
                AND after_state IS NOT NULL
            )
            OR (
                action IN ('rescheduled', 'checked_in', 'completed', 'cancelled')
                AND before_state IS NOT NULL
                AND after_state IS NOT NULL
            )
        ),

    CONSTRAINT appointment_audit_logs_reason_non_empty
        CHECK (btrim(reason) <> '')
);

CREATE INDEX appointment_audit_logs_appointment_id_created_at_id_idx
    ON appointment_audit_logs (appointment_id, created_at DESC, id DESC);

GRANT SELECT, INSERT, UPDATE
ON TABLE appointments
TO clinicops_app;

GRANT SELECT, INSERT
ON TABLE appointment_audit_logs
TO clinicops_app;

-- +goose Down

DROP TABLE appointment_audit_logs;
DROP TABLE appointments;
