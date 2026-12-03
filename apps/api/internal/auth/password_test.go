package auth

import (
	"encoding/base64"
	"strings"
	"testing"
)

// Independent fixture generated with Node.js v26.13.1 (OpenSSL 3.5.9).
// Reproduce the unpadded tag in a Node REPL:
//
//	const { argon2Sync } = require('node:crypto')
//	const params = { message: 'ClinicOps test vector', nonce: 'clinicops-test01',
//	  memory: 65536, passes: 3, parallelism: 4, tagLength: 32 }
//	argon2Sync('argon2id', params).toString('base64').replace(/=+$/, '')
//
// The salt field encodes the ASCII bytes of nonce using unpadded standard Base64.
const (
	vectorPassword = "ClinicOps test vector"
	vectorPrefix   = "$argon2id$v=19$m=65536,t=3,p=4$"
	vectorSalt     = "Y2xpbmljb3BzLXRlc3QwMQ"
	vectorTag      = "gXjjQac/p5czbOC9DFOzoBZoDYGs2Ye0G5gskCv4mas"
	vectorPHC      = vectorPrefix + vectorSalt + "$" + vectorTag
)

func TestVerifyPasswordKnownAnswer(t *testing.T) {
	match, err := VerifyPassword(vectorPassword, vectorPHC)
	if err != nil || !match {
		t.Fatal("verification rejected independent Argon2id vector")
	}
}

func TestHashPasswordFreshSalt(t *testing.T) {
	var previousSalt string
	for range 2 {
		encoded, err := HashPassword(vectorPassword)
		if err != nil {
			t.Fatal("hashing failed")
		}
		fields, ok := strings.CutPrefix(encoded, vectorPrefix)
		if !ok {
			t.Fatal("incorrect PHC profile")
		}
		salt, tag, ok := strings.Cut(fields, "$")
		if !ok {
			t.Fatal("missing PHC separator")
		}
		for _, field := range []struct {
			text string
			size int
		}{{salt, 16}, {tag, 32}} {
			raw, err := base64.RawStdEncoding.DecodeString(field.text)
			if err != nil || len(raw) != field.size || base64.RawStdEncoding.EncodeToString(raw) != field.text {
				t.Fatal("incorrect PHC field length or encoding")
			}
		}
		if salt == previousSalt {
			t.Fatal("repeated salt")
		}
		previousSalt = salt
		match, err := VerifyPassword(vectorPassword, encoded)
		if err != nil || !match {
			t.Fatal("verification rejected generated hash")
		}
	}
}

func TestPasswordExactBytes(t *testing.T) {
	const password = " \tCaf\u00e9\x00\xff\n"
	encoded, err := HashPassword(password)
	if err != nil {
		t.Fatal("hashing rejected valid bytes")
	}
	for _, tc := range []struct {
		name, candidate string
		want            bool
	}{
		{"original", password, true},
		{"incorrect", "different synthetic input", false},
		{"trimmed", strings.TrimSpace(password), false},
		{"decomposed Unicode", " \tCafe\u0301\x00\xff\n", false},
		{"changed byte", " \tCaf\u00e9\x00\xfe\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			match, err := VerifyPassword(tc.candidate, encoded)
			if err != nil || match != tc.want {
				t.Fatal("unexpected verification result")
			}
		})
	}
}

func TestPasswordLength(t *testing.T) {
	atLimit := strings.Repeat("é", 512) // 1024 UTF-8 bytes
	encoded, err := HashPassword(atLimit)
	if err != nil {
		t.Fatal("hashing rejected maximum length")
	}
	match, err := VerifyPassword(atLimit, encoded)
	if err != nil || !match {
		t.Fatal("verification rejected maximum length")
	}
	for _, password := range []string{"", atLimit + "!"} {
		if got, err := HashPassword(password); got != "" || err != ErrInvalidPassword {
			t.Fatal("hashing returned data or an unexpected error for invalid input")
		}
		if match, err := VerifyPassword(password, encoded); match || err != ErrInvalidPassword {
			t.Fatal("verification accepted invalid input or returned an unexpected error")
		}
	}
}

func TestParsePasswordHashRejectsMalformedPHC(t *testing.T) {
	fields := vectorSalt + "$" + vectorTag
	const header = "$argon2id$v=19$"
	for _, tc := range []struct{ name, encoded string }{
		{"empty", ""},
		{"oversized", vectorPHC + strings.Repeat("x", 257-len(vectorPHC))},
		{"missing leading delimiter", vectorPHC[1:]},
		{"missing fields", vectorPrefix},
		{"missing tag separator", vectorPrefix + vectorSalt + vectorTag},
		{"extra field", vectorPHC + "$extra"},
		{"trailing bytes", vectorPHC + "A"},
		{"algorithm", strings.Replace(vectorPHC, "argon2id", "argon2i", 1)},
		{"version", strings.Replace(vectorPHC, "v=19", "v=16", 1)},
		{"missing version", strings.Replace(vectorPHC, "v=19$", "", 1)},
		{"memory excessive", header + "m=4194304,t=3,p=4$" + fields},
		{"zero memory", header + "m=0,t=3,p=4$" + fields},
		{"zero iterations", header + "m=65536,t=0,p=4$" + fields},
		{"zero lanes", header + "m=65536,t=3,p=0$" + fields},
		{"different iterations", header + "m=65536,t=4,p=4$" + fields},
		{"different lanes", header + "m=65536,t=3,p=8$" + fields},
		{"duplicate", header + "m=65536,t=3,p=4,p=4$" + fields},
		{"missing", header + "m=65536,p=4$" + fields},
		{"reordered", header + "t=3,m=65536,p=4$" + fields},
		{"overflow", header + "m=18446744073709551616,t=3,p=4$" + fields},
		{"leading zero", header + "m=065536,t=3,p=4$" + fields},
		{"malformed number", header + "m=65536,t=3x,p=4$" + fields},
		{"parameter whitespace", header + "m=65536, t=3,p=4$" + fields},
		{"empty salt", vectorPrefix + "$" + vectorTag},
		{"empty tag", vectorPrefix + vectorSalt + "$"},
		{"short salt", vectorPrefix + vectorSalt[:20] + "$" + vectorTag},
		{"long salt", vectorPrefix + vectorSalt + "A$" + vectorTag},
		{"short tag", vectorPHC[:len(vectorPHC)-1]},
		{"long tag", vectorPHC + "AABB"},
		{"invalid salt alphabet", vectorPrefix + "!" + vectorSalt[1:] + "$" + vectorTag},
		{"URL-safe tag alphabet", strings.Replace(vectorPHC, "/", "_", 1)},
		{"salt padding", vectorPrefix + vectorSalt + "==$" + vectorTag},
		{"tag padding", vectorPHC + "="},
		{"salt unused bits", vectorPrefix + vectorSalt[:21] + "R$" + vectorTag},
		{"tag unused bits", vectorPHC[:len(vectorPHC)-1] + "t"},
		{"salt CRLF", vectorPrefix + vectorSalt[:20] + "\r\n$" + vectorTag},
		{"tag newline", vectorPHC[:len(vectorPHC)-1] + "\n"},
		{"embedded space", vectorPrefix + vectorSalt + "$ " + vectorTag[1:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			salt, hash, err := parsePasswordHash(tc.encoded)
			if err != ErrInvalidPasswordHash || salt != nil || hash != nil {
				t.Fatal("parser failed to reject malformed PHC with the safe sentinel")
			}
		})
	}
}

func TestVerifyPasswordRejectsProfileBeforeHashing(t *testing.T) {
	// A same-length, unsupported profile must take the allocation-free prefix
	// rejection path. Even one Argon2 derivation would allocate its working memory.
	invalid := strings.Replace(vectorPHC, "t=3", "t=2", 1)
	allocs := testing.AllocsPerRun(1, func() {
		match, err := VerifyPassword(vectorPassword, invalid)
		if match || err != ErrInvalidPasswordHash {
			t.Fatal("unexpected result for unsupported profile")
		}
	})
	if allocs != 0 {
		t.Errorf("unsupported profile allocated %v objects", allocs)
	}
}

func BenchmarkHashPassword(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if _, err := HashPassword(vectorPassword); err != nil {
			b.Fatal("hashing failed")
		}
	}
}

func BenchmarkVerifyPassword(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if match, err := VerifyPassword(vectorPassword, vectorPHC); err != nil || !match {
			b.Fatal("verification failed")
		}
	}
}
