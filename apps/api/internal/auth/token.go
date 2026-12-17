package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

var (
	ErrInvalidSessionToken    = errors.New("invalid session token")
	ErrSessionTokenGeneration = errors.New("session token generation failed")
)

const sessionTokenBytes = 32

var sessionTokenEncoding = base64.RawURLEncoding.Strict()

// GenerateSessionToken returns an opaque bearer token and the digest to store.
// Go 1.27.4's rand.Read terminates the process on a randomness failure.
// ErrSessionTokenGeneration is reserved for a returned error.
func GenerateSessionToken() (token string, tokenHash [32]byte, err error) {
	var raw [sessionTokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", [32]byte{}, ErrSessionTokenGeneration
	}
	return sessionTokenEncoding.EncodeToString(raw[:]), sha256.Sum256(raw[:]), nil
}

// HashSessionToken validates the token format and hashes the decoded bytes.
// Session existence and validity are checked by the caller.
func HashSessionToken(token string) ([32]byte, error) {
	if len(token) != sessionTokenEncoding.EncodedLen(sessionTokenBytes) {
		return [32]byte{}, ErrInvalidSessionToken
	}
	var raw [sessionTokenBytes]byte
	n, err := sessionTokenEncoding.Decode(raw[:], []byte(token))
	// Strict decoding rejects nonzero trailing bits but skips CR and LF.
	// With exactly 43 input bytes, skipping any byte yields fewer than 32 bytes.
	if err != nil || n != len(raw) {
		return [32]byte{}, ErrInvalidSessionToken
	}
	return sha256.Sum256(raw[:]), nil
}
