package postgres

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

func verifier(password string) (string, error) {
	const saltSize = 16
	const rounds = 4096
	salt := make([]byte, saltSize)
	rand.Read(salt)
	salted, err := pbkdf2.Key(sha256.New, password, salt, rounds, sha256.Size)
	if err != nil {
		return "", fmt.Errorf("derive SCRAM verifier: %w", err)
	}

	key := func(label string) []byte {
		mac := hmac.New(sha256.New, salted)
		mac.Write([]byte(label))

		return mac.Sum(nil)
	}
	stored := sha256.Sum256(key("Client Key"))
	encode := base64.StdEncoding.EncodeToString

	return fmt.Sprintf(
		"SCRAM-SHA-256$%d:%s$%s:%s",
		rounds,
		encode(salt),
		encode(stored[:]),
		encode(key("Server Key")),
	), nil
}
