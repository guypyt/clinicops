package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

// Synthetic fixture generated independently with Python 3.9.6:
//
//	python3 -c 'import base64, hashlib; raw = bytes(range(224, 256)); print(base64.urlsafe_b64encode(raw).rstrip(b"=").decode(), hashlib.sha256(raw).hexdigest())'
const (
	tokenVector    = "4OHi4-Tl5ufo6err7O3u7_Dx8vP09fb3-Pn6-_z9_v8"
	tokenDigestHex = "9432c1a7d343fcfacb164bdc44ff71c1281c004886b1c428419088d06cd3561a"
)

func TestGenerateSessionToken(t *testing.T) {
	seen := make(map[string]bool)
	for range 128 {
		token, digest, err := GenerateSessionToken()
		if err != nil {
			t.Fatal("token generation failed")
		}
		if seen[token] {
			t.Fatal("duplicate token in sample")
		}
		seen[token] = true

		raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
		if len(token) != 43 || err != nil || len(raw) != 32 || base64.RawURLEncoding.EncodeToString(raw) != token {
			t.Fatal("generated token is not canonical unpadded Base64URL for 32 bytes")
		}
		if digest != sha256.Sum256(raw) {
			t.Fatal("generated digest differs from SHA-256 of the raw bytes")
		}
		got, err := HashSessionToken(token)
		if err != nil || got != digest {
			t.Fatal("generated token failed digest round trip")
		}
	}
}

func TestHashSessionTokenKnownAnswer(t *testing.T) {
	digest, err := HashSessionToken(tokenVector)
	if err != nil || hex.EncodeToString(digest[:]) != tokenDigestHex {
		t.Fatal("digest differs from the independent Python fixture")
	}
}

func TestHashSessionTokenUnissued(t *testing.T) {
	var raw [32]byte
	digest, err := HashSessionToken(strings.Repeat("A", 43))
	if err != nil || digest != sha256.Sum256(raw[:]) {
		t.Fatal("expected a digest for a canonical all-zero token")
	}
}

func checkInvalidSessionToken(t *testing.T, token string) {
	t.Helper()
	digest, err := HashSessionToken(token)
	if err != ErrInvalidSessionToken || err.Error() != "invalid session token" {
		t.Fatal("expected fixed invalid-token error")
	}
	if digest != [32]byte{} {
		t.Fatal("invalid input returned a nonzero digest")
	}
}

func TestHashSessionTokenInvalid(t *testing.T) {
	for _, tc := range []struct{ name, token string }{
		{"empty", ""},
		{"42 bytes", tokenVector[:42]},
		{"44 bytes", tokenVector + "A"},
		{"one MiB", strings.Repeat("A", 1<<20)},
		{"padded", tokenVector + "="},
		{"embedded padding", tokenVector[:42] + "="},
		{"standard plus", strings.Replace(tokenVector, "-", "+", 1)},
		{"standard slash", strings.Replace(tokenVector, "_", "/", 1)},
		{"leading space", " " + tokenVector[1:]},
		{"trailing space", tokenVector[:42] + " "},
		{"tab", tokenVector[:10] + "\t" + tokenVector[11:]},
		{"CR", tokenVector[:10] + "\r" + tokenVector[11:]},
		{"LF", tokenVector[:10] + "\n" + tokenVector[11:]},
		{"CRLF", tokenVector[:10] + "\r\n" + tokenVector[12:]},
		{"appended newline", tokenVector + "\n"},
		{"NUL", tokenVector[:10] + "\x00" + tokenVector[11:]},
		{"Unicode", tokenVector[:10] + "é" + tokenVector[12:]},
		{"invalid UTF-8", "\xff" + tokenVector[1:]},
		{"punctuation", "!" + tokenVector[1:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkInvalidSessionToken(t, tc.token)
		})
	}
}

func TestHashSessionTokenRejectsAliases(t *testing.T) {
	// The final character '8' has two unused low bits. Each alternative
	// decodes to the same bytes when the decoder ignores those bits.
	for _, last := range "9-_" {
		alias := tokenVector[:42] + string(last)
		raw, err := base64.RawURLEncoding.DecodeString(alias)
		if err != nil || base64.RawURLEncoding.EncodeToString(raw) != tokenVector {
			t.Fatal("invalid alias fixture")
		}
		checkInvalidSessionToken(t, alias)
	}
}

func FuzzHashSessionToken(f *testing.F) {
	for _, seed := range []string{
		tokenVector, strings.Repeat("A", 43), "", tokenVector[:42], tokenVector + "=",
		tokenVector[:42] + "9", "\r" + tokenVector[1:], "\n" + tokenVector[1:], "+" + tokenVector[1:],
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, token string) {
		if len(token) != 43 {
			checkInvalidSessionToken(t, token)
			return
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
		if err != nil || len(raw) != 32 || base64.RawURLEncoding.EncodeToString(raw) != token {
			checkInvalidSessionToken(t, token)
			return
		}
		digest, err := HashSessionToken(token)
		if err != nil || digest != sha256.Sum256(raw) {
			t.Fatal("canonical token rejected or incorrectly hashed")
		}
	})
}

func BenchmarkGenerateSessionToken(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := GenerateSessionToken(); err != nil {
			b.Fatal("token generation failed")
		}
	}
}

func BenchmarkHashSessionToken(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, err := HashSessionToken(tokenVector); err != nil {
			b.Fatal("token hashing failed")
		}
	}
}
