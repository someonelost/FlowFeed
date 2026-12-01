package core

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
)

const (
	defaultPasswordIterations = 600000
	minPasswordIterations     = 100000
	maxPasswordIterations     = 2000000
	passwordSaltSize          = 16
	passwordKeySize           = 32
)

// The format is deliberately versioned by its algorithm identifier. Parsing is
// bounded before allocating or deriving, so corrupt database records cannot
// request arbitrary CPU or memory.
func hashPassword(password string, iterations int) (string, error) {
	if iterations < minPasswordIterations || iterations > maxPasswordIterations {
		return "", invalid("password iterations")
	}
	salt := make([]byte, passwordSaltSize)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("password salt: %w", err)
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, passwordKeySize)
	if err != nil {
		return "", fmt.Errorf("derive password: %w", err)
	}
	return encodePassword(iterations, salt, key), nil
}

func encodePassword(iterations int, salt, key []byte) string {
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iterations,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

func verifyPassword(encoded, password string) bool {
	if len(encoded) > 256 || len(password) > 128 {
		return false
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < minPasswordIterations || iterations > maxPasswordIterations {
		return false
	}
	salt, err := base64.RawStdEncoding.Strict().DecodeString(parts[2])
	if err != nil || len(salt) != passwordSaltSize {
		return false
	}
	expected, err := base64.RawStdEncoding.Strict().DecodeString(parts[3])
	if err != nil || len(expected) != passwordKeySize {
		return false
	}
	actual, err := pbkdf2.Key(sha256.New, password, salt, iterations, passwordKeySize)
	return err == nil && subtle.ConstantTimeCompare(actual, expected) == 1
}
