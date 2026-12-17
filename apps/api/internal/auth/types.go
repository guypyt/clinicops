package auth

import "time"

// LoginResult carries a committed bearer token to the transport layer.
type LoginResult struct {
	Principal Principal
	Token     string `json:"-"`
	ExpiresAt time.Time
}

// Principal contains the staff identity and current role for a valid session.
type Principal struct {
	StaffID int64
	Role    string
}

type credentialRecord struct {
	StaffID      int64
	PasswordHash string
	IsActive     bool
}

type lockedStaffRecord struct {
	StaffID      int64
	PasswordHash string
	Role         string
	IsActive     bool
}
