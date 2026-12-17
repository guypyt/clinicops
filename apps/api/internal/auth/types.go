package auth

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
