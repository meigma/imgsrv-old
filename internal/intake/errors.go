package intake

import "errors"

var (
	// ErrInvalid reports an invalid intake value or state transition.
	ErrInvalid = errors.New("intake: invalid")

	// ErrNotFound reports missing durable intake state.
	ErrNotFound = errors.New("intake: not found")

	// ErrConflict reports a rejected intake transition.
	ErrConflict = errors.New("intake: conflict")

	// ErrUnsupportedBackend reports an upload backend kind with no adapter.
	ErrUnsupportedBackend = errors.New("intake: unsupported backend")

	// ErrUploadIncomplete reports backend state that is not ready to claim.
	ErrUploadIncomplete = errors.New("intake: upload incomplete")
)
