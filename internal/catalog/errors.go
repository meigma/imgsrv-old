package catalog

import "errors"

var (
	// ErrActivePublication reports that an identity already has an unfinished publication job.
	ErrActivePublication = errors.New("catalog: active publication exists")

	// ErrConflict reports that the requested operation conflicts with existing catalog state.
	ErrConflict = errors.New("catalog: conflict")

	// ErrInvalid reports that an operation input is invalid.
	ErrInvalid = errors.New("catalog: invalid input")

	// ErrNotFound reports that the requested catalog record does not exist.
	ErrNotFound = errors.New("catalog: not found")
)
