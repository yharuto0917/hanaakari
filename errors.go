package hanaakari

import "errors"

// Sentinel errors returned by session lifecycle, option resolution, and run execution.
var (
	// ErrSessionClosed indicates that an operation was attempted on a closed session.
	ErrSessionClosed = errors.New("hanaakari: session is closed")
	// ErrSessionBusy indicates that a session already has an active run in progress.
	ErrSessionBusy = errors.New("hanaakari: session is busy")
	// ErrInvalidOption indicates that one or more session options failed validation.
	ErrInvalidOption = errors.New("hanaakari: invalid option")
	// ErrWorkDirRequired indicates that the selected preset requires an explicit working directory.
	ErrWorkDirRequired = errors.New("hanaakari: work directory is required")
	// ErrMaxLLMCallsExceeded indicates that a run exceeded its configured LLM call limit.
	ErrMaxLLMCallsExceeded = errors.New("hanaakari: max LLM calls exceeded")
)
