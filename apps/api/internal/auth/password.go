package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"strings"

	"golang.org/x/crypto/argon2"
)

var (
	ErrInvalidPassword     = errors.New("invalid password")
	ErrInvalidPasswordHash = errors.New("invalid password hash")
	ErrPasswordHashing     = errors.New("password hashing failed")
)

const (
	passwordHashPrefix = "$argon2id$v=19$m=65536,t=3,p=4$"
	saltBytes          = 16
	hashBytes          = 32
)

var passwordEncoding = base64.RawStdEncoding.Strict()

// HashPassword hashes the exact password bytes with a fresh random salt.
func HashPassword(password string) (string, error) {
	if !validPassword(password) {
		return "", ErrInvalidPassword
	}
	var salt [saltBytes]byte
	if _, err := io.ReadFull(rand.Reader, salt[:]); err != nil {
		return "", ErrPasswordHashing
	}
	hash := derivePasswordHash(password, salt[:])
	return passwordHashPrefix + passwordEncoding.EncodeToString(salt[:]) + "$" + passwordEncoding.EncodeToString(hash), nil
}

// VerifyPassword returns false and a nil error for a valid hash that does not match.
func VerifyPassword(password string, encodedHash string) (bool, error) {
	if !validPassword(password) {
		return false, ErrInvalidPassword
	}
	salt, stored, err := parsePasswordHash(encodedHash)
	if err != nil {
		return false, err
	}
	derived := derivePasswordHash(password, salt)
	return subtle.ConstantTimeCompare(derived, stored) == 1, nil
}

func validPassword(password string) bool {
	return len(password) > 0 && len(password) <= 1024
}

func derivePasswordHash(password string, salt []byte) []byte {
	const iterations, memoryKiB, parallelism = 3, 65536, 4
	return argon2.IDKey([]byte(password), salt, iterations, memoryKiB, parallelism, hashBytes)
}

func parsePasswordHash(encoded string) (salt, hash []byte, err error) {
	if len(encoded) > 256 {
		return nil, nil, ErrInvalidPasswordHash
	}
	fields, ok := strings.CutPrefix(encoded, passwordHashPrefix)
	if !ok {
		return nil, nil, ErrInvalidPasswordHash
	}
	saltField, hashField, ok := strings.Cut(fields, "$")
	if !ok {
		return nil, nil, ErrInvalidPasswordHash
	}
	salt, ok = decodePasswordField(saltField, saltBytes)
	if !ok {
		return nil, nil, ErrInvalidPasswordHash
	}
	hash, ok = decodePasswordField(hashField, hashBytes)
	if !ok {
		return nil, nil, ErrInvalidPasswordHash
	}
	return salt, hash, nil
}

func decodePasswordField(field string, size int) ([]byte, bool) {
	if len(field) != passwordEncoding.EncodedLen(size) {
		return nil, false
	}
	decoded, err := passwordEncoding.DecodeString(field)
	// Strict decoding checks unused bits but skips CR and LF. At the exact
	// encoded length, any skipped byte leaves the decoded field too short.
	return decoded, err == nil && len(decoded) == size
}
