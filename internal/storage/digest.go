package storage

import (
	"crypto/sha256"
	"path"
)

const (
	// AlgorithmSHA256 identifies the only digest algorithm supported by imgsrv storage.
	AlgorithmSHA256 = "sha256"

	digestHexLength   = sha256.Size * 2
	digestShardLength = 2
)

// Digest is a validated lowercase sha256 digest.
type Digest string

// ParseSHA256Digest validates a lowercase hex sha256 digest.
func ParseSHA256Digest(value string) (Digest, error) {
	if len(value) != digestHexLength {
		return "", invalidDigestError{value: value}
	}
	for _, char := range value {
		if !isLowerHex(char) {
			return "", invalidDigestError{value: value}
		}
	}

	return Digest(value), nil
}

// Validate verifies that the digest is canonical lowercase sha256 hex.
func (digest Digest) Validate() error {
	_, err := ParseSHA256Digest(digest.String())

	return err
}

// String returns the digest as lowercase hex.
func (digest Digest) String() string {
	return string(digest)
}

// Shard returns the first two digest characters used as the CAS shard directory.
func (digest Digest) Shard() string {
	value := digest.String()
	if len(value) < digestShardLength {
		return ""
	}

	return value[:digestShardLength]
}

// PublishedImageKey returns the canonical slash-separated key for a published image.
func PublishedImageKey(digest Digest) (string, error) {
	if err := digest.Validate(); err != nil {
		return "", err
	}

	return path.Join("cas", AlgorithmSHA256, digest.Shard(), digest.String()), nil
}

func isLowerHex(char rune) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'f'
}
