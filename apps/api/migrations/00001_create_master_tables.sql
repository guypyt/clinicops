-- +goose Up

CREATE TABLE staff (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    full_name TEXT NOT NULL,
    role TEXT NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT staff_email_unique
        UNIQUE (email),

    CONSTRAINT staff_email_normalized
        CHECK (email <> '' AND email = lower(btrim(email))),

    CONSTRAINT staff_password_hash_non_empty
        CHECK (btrim(password_hash) <> ''),

    CONSTRAINT staff_full_name_trimmed_non_empty
        CHECK (full_name <> '' AND full_name = btrim(full_name)),

    CONSTRAINT staff_role_valid
        CHECK (role IN ('admin', 'staff'))
);

CREATE TABLE patients (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hn TEXT NOT NULL,
    full_name TEXT NOT NULL,
    phone TEXT,
    email TEXT,
    date_of_birth DATE,
    notes TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT patients_hn_unique
        UNIQUE (hn),

    CONSTRAINT patients_hn_normalized
        CHECK (hn <> '' AND hn = upper(btrim(hn))),

    CONSTRAINT patients_full_name_trimmed_non_empty
        CHECK (full_name <> '' AND full_name = btrim(full_name)),

    CONSTRAINT patients_phone_non_empty
        CHECK (btrim(phone) <> ''),

    CONSTRAINT patients_email_non_empty
        CHECK (btrim(email) <> ''),

    CONSTRAINT patients_notes_non_empty
        CHECK (btrim(notes) <> '')
);

CREATE TABLE doctors (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    full_name TEXT NOT NULL,
    specialty TEXT NOT NULL,
    license_number TEXT,
    email TEXT,
    phone TEXT,
    is_active BOOLEAN NOT NULL DEFAULT true,
    deactivated_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT doctors_license_number_unique
        UNIQUE (license_number),

    CONSTRAINT doctors_full_name_trimmed_non_empty
        CHECK (full_name <> '' AND full_name = btrim(full_name)),

    CONSTRAINT doctors_specialty_trimmed_non_empty
        CHECK (specialty <> '' AND specialty = btrim(specialty)),

    CONSTRAINT doctors_license_number_trimmed_non_empty
        CHECK (license_number <> '' AND license_number = btrim(license_number)),

    CONSTRAINT doctors_email_non_empty
        CHECK (btrim(email) <> ''),

    CONSTRAINT doctors_phone_non_empty
        CHECK (btrim(phone) <> ''),

    CONSTRAINT doctors_active_deactivated_at_consistent
        CHECK (
            (is_active = true AND deactivated_at IS NULL)
            OR (is_active = false AND deactivated_at IS NOT NULL)
        )
);

GRANT SELECT, INSERT, UPDATE
ON TABLE staff, patients, doctors
TO clinicops_app;

-- +goose Down

DROP TABLE doctors;
DROP TABLE patients;
DROP TABLE staff;
