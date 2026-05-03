package storage

import (
	"errors"
	"fmt"
)

// ErrInvalid means a storage input or durable reference is malformed.
var ErrInvalid = errors.New("storage: invalid input")

// ErrNotFound means a pending or published storage object does not exist.
var ErrNotFound = errors.New("storage: not found")

// ErrConflict means a storage object already exists with incompatible content.
var ErrConflict = errors.New("storage: conflict")

// ErrDigestMismatch means bytes did not match the digest they were expected to have.
var ErrDigestMismatch = errors.New("storage: digest mismatch")

// ErrCorrupt means an existing durable object violates its storage invariant.
var ErrCorrupt = errors.New("storage: corrupt object")

// IsInvalid reports whether err describes malformed storage input.
func IsInvalid(err error) bool {
	return errors.Is(err, ErrInvalid)
}

// IsNotFound reports whether err means a storage object does not exist.
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

// IsConflict reports whether err means a storage object already exists with incompatible content.
func IsConflict(err error) bool {
	return errors.Is(err, ErrConflict)
}

// IsDigestMismatch reports whether err means bytes did not match their expected digest.
func IsDigestMismatch(err error) bool {
	return errors.Is(err, ErrDigestMismatch)
}

// IsCorrupt reports whether err means an existing durable object is corrupt.
func IsCorrupt(err error) bool {
	return errors.Is(err, ErrCorrupt)
}

type invalidDigestError struct {
	value string
}

func (err invalidDigestError) Error() string {
	return fmt.Sprintf("storage: invalid sha256 digest %q", err.value)
}

func (err invalidDigestError) Unwrap() error {
	return ErrInvalid
}

type digestMismatchError struct {
	expected Digest
	actual   Digest
}

func (err digestMismatchError) Error() string {
	return fmt.Sprintf("storage: digest mismatch: expected %s, got %s", err.expected, err.actual)
}

func (err digestMismatchError) Unwrap() error {
	return ErrDigestMismatch
}

type notFoundError struct {
	kind string
	key  string
}

func (err notFoundError) Error() string {
	return fmt.Sprintf("storage: %s %q not found", err.kind, err.key)
}

func (err notFoundError) Unwrap() error {
	return ErrNotFound
}

type nonRegularObjectError struct {
	kind string
	key  string
}

func (err nonRegularObjectError) Error() string {
	return fmt.Sprintf("storage: %s %q is not a regular file", err.kind, err.key)
}

func (err nonRegularObjectError) Unwrap() error {
	return ErrInvalid
}

type corruptObjectError struct {
	key string
	err error
}

func (err corruptObjectError) Error() string {
	return fmt.Sprintf("storage: object %q is corrupt: %v", err.key, err.err)
}

func (err corruptObjectError) Unwrap() error {
	return errors.Join(ErrCorrupt, err.err)
}
