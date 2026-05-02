package rqlite

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

const uploadSessionSelectColumns = `
	id,
	backend_kind,
	backend_id,
	state,
	release_name,
	version,
	os,
	architecture,
	variant,
	format,
	publish_metadata_json,
	expires_at,
	job_id,
	created_at,
	updated_at
`

// CreateUploadSession creates durable upload-session state.
func (store *Store) CreateUploadSession(
	ctx context.Context,
	input intake.CreateUploadSessionInput,
) (intake.UploadSession, error) {
	if err := input.Validate(); err != nil {
		return intake.UploadSession{}, err
	}

	_, err := store.client.execute(ctx, false, []statement{sqlStatement(`
		INSERT INTO upload_sessions (
			id, backend_kind, backend_id, state,
			release_name, version, os, architecture, variant, format, publish_metadata_json,
			expires_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		input.ID,
		input.BackendRef.Kind,
		input.BackendRef.ID,
		intake.UploadSessionUploading,
		input.Intent.Identity.ReleaseName,
		input.Intent.Identity.Version,
		input.Intent.Identity.OS,
		input.Intent.Identity.Architecture,
		input.Intent.Identity.Variant,
		input.Intent.Format,
		input.Intent.PublishMetadataJSON,
		formatTimestamp(input.ExpiresAt),
		formatTimestamp(input.CreatedAt),
		formatTimestamp(input.CreatedAt),
	)})
	if err != nil {
		return intake.UploadSession{}, mapIntakeRqliteConflict(err, "create upload session")
	}

	return store.getUploadSession(ctx, input.ID)
}

// GetUploadSession returns durable upload-session state.
func (store *Store) GetUploadSession(
	ctx context.Context,
	id intake.UploadSessionID,
) (intake.UploadSession, error) {
	if err := id.Validate(); err != nil {
		return intake.UploadSession{}, err
	}

	return store.getUploadSession(ctx, id)
}

// MarkUploadSessionFinished marks a backend upload complete.
func (store *Store) MarkUploadSessionFinished(
	ctx context.Context,
	input intake.MarkUploadSessionFinishedInput,
) (intake.UploadSession, error) {
	if err := input.Validate(); err != nil {
		return intake.UploadSession{}, err
	}

	results, err := store.client.execute(ctx, false, []statement{sqlStatement(`
		UPDATE upload_sessions
		SET state = ?, updated_at = ?
		WHERE id = ?
			AND state IN ('uploading', 'finished_unclaimed')
	`,
		intake.UploadSessionFinishedUnclaimed,
		formatTimestamp(input.FinishedAt),
		input.ID,
	)})
	if err != nil {
		return intake.UploadSession{}, fmt.Errorf("mark upload session finished: %w", err)
	}
	if err := store.requireUploadSessionAffected(ctx, results[0], input.ID, "mark finished"); err != nil {
		return intake.UploadSession{}, err
	}

	return store.getUploadSession(ctx, input.ID)
}

// BeginUploadSessionClaim marks an upload session as being claimed.
func (store *Store) BeginUploadSessionClaim(
	ctx context.Context,
	input intake.BeginUploadSessionClaimInput,
) (intake.UploadSession, error) {
	if err := input.Validate(); err != nil {
		return intake.UploadSession{}, err
	}

	results, err := store.client.execute(ctx, false, []statement{sqlStatement(`
		UPDATE upload_sessions
		SET state = ?, updated_at = ?
		WHERE id = ?
			AND state IN ('finished_unclaimed', 'claiming')
	`,
		intake.UploadSessionClaiming,
		formatTimestamp(input.ClaimingAt),
		input.ID,
	)})
	if err != nil {
		return intake.UploadSession{}, fmt.Errorf("begin upload session claim: %w", err)
	}
	if err := store.requireUploadSessionAffected(ctx, results[0], input.ID, "begin claim"); err != nil {
		return intake.UploadSession{}, err
	}

	return store.getUploadSession(ctx, input.ID)
}

// ClaimUploadSessionWithJobAndSource creates a queued job/source and marks the upload session claimed atomically.
func (store *Store) ClaimUploadSessionWithJobAndSource(
	ctx context.Context,
	input intake.ClaimUploadSessionWithJobAndSourceInput,
) (catalog.PublicationJob, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	session, err := store.getUploadSession(ctx, input.SessionID)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if session.State != intake.UploadSessionClaiming {
		return catalog.PublicationJob{}, fmt.Errorf(
			"%w: upload session %q is not claiming",
			intake.ErrConflict,
			input.SessionID,
		)
	}
	if claimErr := validateClaimMatchesIntent(session, input); claimErr != nil {
		return catalog.PublicationJob{}, claimErr
	}

	activeKey := input.Job.ActiveKey()
	active, err := store.activePublicationExists(ctx, activeKey)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if active {
		return catalog.PublicationJob{}, activePublicationError(input.Job.Identity, input.Job.Format)
	}

	results, err := store.client.execute(ctx, true, []statement{
		insertJobForClaimingSessionStatement(input.SessionID, catalog.Job{
			ID:              input.Job.ID,
			Kind:            catalog.JobKindPublication,
			State:           catalog.JobQueued,
			Phase:           catalog.JobPhaseReceived,
			ProgressPercent: 0,
			ActiveKey:       activeKey,
			CreatedAt:       input.Job.CreatedAt,
			UpdatedAt:       input.Job.CreatedAt,
		}),
		insertPublicationJobForClaimingSessionStatement(input.SessionID, input.Job),
		insertPublicationSourceArtifactForClaimingSessionStatement(input.SessionID, input.Job.ID, input.Source),
		sqlStatement(`
			UPDATE upload_sessions
			SET state = ?, job_id = ?, updated_at = ?
			WHERE id = ?
				AND state = 'claiming'
		`,
			intake.UploadSessionClaimed,
			input.Job.ID,
			formatTimestamp(input.ClaimedAt),
			input.SessionID,
		),
	})
	if err != nil {
		activeErr, activeCheckErr := store.activePublicationExists(ctx, activeKey)
		if activeCheckErr == nil && activeErr {
			return catalog.PublicationJob{}, activePublicationError(input.Job.Identity, input.Job.Format)
		}

		return catalog.PublicationJob{}, mapRqliteConflict(err, "claim upload session")
	}
	if err := store.requireUploadSessionAffected(ctx, results[3], input.SessionID, "claim"); err != nil {
		return catalog.PublicationJob{}, err
	}

	return store.GetPublicationJob(ctx, input.Job.ID)
}

func insertJobForClaimingSessionStatement(sessionID intake.UploadSessionID, job catalog.Job) statement {
	return sqlStatement(`
			INSERT INTO jobs (
				id, kind, state, phase, progress_percent, active_key,
				created_at, updated_at
			)
			SELECT ?, ?, ?, ?, ?, ?, ?, ?
			FROM upload_sessions
			WHERE id = ?
				AND state = 'claiming'
		`,
		job.ID,
		job.Kind,
		job.State,
		job.Phase,
		job.ProgressPercent,
		job.ActiveKey,
		formatTimestamp(job.CreatedAt),
		formatTimestamp(job.UpdatedAt),
		sessionID,
	)
}

func insertPublicationJobForClaimingSessionStatement(
	sessionID intake.UploadSessionID,
	input catalog.CreatePublicationJobInput,
) statement {
	return sqlStatement(`
		INSERT INTO publication_jobs (
			job_id, release_name, version, os, architecture, variant, format, publish_metadata_json
		)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?
		FROM upload_sessions
		WHERE id = ?
			AND state = 'claiming'
	`,
		input.ID,
		input.Identity.ReleaseName,
		input.Identity.Version,
		input.Identity.OS,
		input.Identity.Architecture,
		input.Identity.Variant,
		input.Format,
		input.PublishMetadataJSON,
		sessionID,
	)
}

func insertPublicationSourceArtifactForClaimingSessionStatement(
	sessionID intake.UploadSessionID,
	jobID catalog.JobID,
	source catalog.AcceptedSourceArtifact,
) statement {
	return sqlStatement(`
			INSERT INTO publication_source_artifacts (
				job_id, format, source_filename, source_location_kind, source_location_value, source_sha256, size_bytes
			)
			SELECT ?, ?, ?, ?, ?, ?, ?
			FROM upload_sessions
			WHERE id = ?
				AND state = 'claiming'
		`,
		jobID,
		source.Format,
		source.SourceFilename,
		source.Location.Kind,
		source.Location.Value,
		source.SourceSHA256.String(),
		source.SizeBytes,
		sessionID,
	)
}

// AbandonUploadSession marks an incomplete upload session abandoned.
func (store *Store) AbandonUploadSession(
	ctx context.Context,
	input intake.AbandonUploadSessionInput,
) (intake.UploadSession, error) {
	if err := input.Validate(); err != nil {
		return intake.UploadSession{}, err
	}

	results, err := store.client.execute(ctx, false, []statement{sqlStatement(`
		UPDATE upload_sessions
		SET state = ?, updated_at = ?
		WHERE id = ?
			AND state IN ('uploading', 'finished_unclaimed', 'claiming', 'abandoned')
	`,
		intake.UploadSessionAbandoned,
		formatTimestamp(input.AbandonedAt),
		input.ID,
	)})
	if err != nil {
		return intake.UploadSession{}, fmt.Errorf("abandon upload session: %w", err)
	}
	if err := store.requireUploadSessionAffected(ctx, results[0], input.ID, "abandon"); err != nil {
		return intake.UploadSession{}, err
	}

	return store.getUploadSession(ctx, input.ID)
}

// ListReconcilableUploadSessions returns sessions that need recovery work.
func (store *Store) ListReconcilableUploadSessions(
	ctx context.Context,
	now time.Time,
) ([]intake.UploadSession, error) {
	if now.IsZero() {
		return nil, fmt.Errorf("%w: now is required", intake.ErrInvalid)
	}

	rows, err := store.client.queryWeak(ctx, `
		SELECT `+uploadSessionSelectColumns+`
		FROM upload_sessions
		WHERE state IN ('finished_unclaimed', 'claiming')
			OR (state = 'uploading' AND backend_kind = 'tus')
			OR (state = 'uploading' AND expires_at <= ?)
		ORDER BY created_at, id
	`, formatTimestamp(now))
	if err != nil {
		return nil, fmt.Errorf("list reconcilable upload sessions: %w", err)
	}

	sessions := make([]intake.UploadSession, 0, len(rows))
	for _, row := range rows {
		session, err := scanUploadSession(row)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}

	return sessions, nil
}

func (store *Store) getUploadSession(
	ctx context.Context,
	id intake.UploadSessionID,
) (intake.UploadSession, error) {
	rows, err := store.client.query(ctx, `
		SELECT `+uploadSessionSelectColumns+`
		FROM upload_sessions
		WHERE id = ?
	`, id)
	if err != nil {
		return intake.UploadSession{}, fmt.Errorf("get upload session: %w", err)
	}
	if len(rows) == 0 {
		return intake.UploadSession{}, fmt.Errorf("%w: upload session", intake.ErrNotFound)
	}

	return scanUploadSession(rows[0])
}

func scanUploadSession(row map[string]any) (intake.UploadSession, error) {
	var session intake.UploadSession
	var err error

	id, err := stringValue(row, "id")
	if err != nil {
		return intake.UploadSession{}, err
	}
	session.ID = intake.UploadSessionID(id)
	backendKind, err := stringValue(row, "backend_kind")
	if err != nil {
		return intake.UploadSession{}, err
	}
	session.BackendRef.Kind = intake.UploadBackendKind(backendKind)
	if session.BackendRef.ID, err = stringValue(row, "backend_id"); err != nil {
		return intake.UploadSession{}, err
	}
	state, err := stringValue(row, "state")
	if err != nil {
		return intake.UploadSession{}, err
	}
	session.State = intake.UploadSessionState(state)
	if session.Intent.Identity.ReleaseName, err = stringValue(row, "release_name"); err != nil {
		return intake.UploadSession{}, err
	}
	if session.Intent.Identity.Version, err = stringValue(row, "version"); err != nil {
		return intake.UploadSession{}, err
	}
	if session.Intent.Identity.OS, err = stringValue(row, "os"); err != nil {
		return intake.UploadSession{}, err
	}
	if session.Intent.Identity.Architecture, err = stringValue(row, "architecture"); err != nil {
		return intake.UploadSession{}, err
	}
	if session.Intent.Identity.Variant, err = stringValue(row, "variant"); err != nil {
		return intake.UploadSession{}, err
	}
	format, err := stringValue(row, "format")
	if err != nil {
		return intake.UploadSession{}, err
	}
	session.Intent.Format = catalog.ImageFormat(format)
	if session.Intent.PublishMetadataJSON, err = stringValue(row, "publish_metadata_json"); err != nil {
		return intake.UploadSession{}, err
	}
	expiresAt, err := stringValue(row, "expires_at")
	if err != nil {
		return intake.UploadSession{}, err
	}
	if session.ExpiresAt, err = parseTimestamp(expiresAt); err != nil {
		return intake.UploadSession{}, err
	}
	jobID, err := optionalStringValue(row, "job_id")
	if err != nil {
		return intake.UploadSession{}, err
	}
	session.JobID = catalog.JobID(jobID)

	return session, nil
}

func (store *Store) requireUploadSessionAffected(
	ctx context.Context,
	result result,
	id intake.UploadSessionID,
	action string,
) error {
	affected, err := resultRowsAffected(result)
	if err != nil {
		return err
	}
	if affected > 0 {
		return nil
	}

	existing, err := store.getUploadSession(ctx, id)
	if err != nil {
		return err
	}

	return fmt.Errorf("%w: upload session %q cannot %s from state %q",
		intake.ErrConflict,
		id,
		action,
		existing.State,
	)
}

func validateClaimMatchesIntent(
	session intake.UploadSession,
	input intake.ClaimUploadSessionWithJobAndSourceInput,
) error {
	if session.Intent.Identity != input.Job.Identity ||
		session.Intent.Format != input.Job.Format ||
		session.Intent.PublishMetadataJSON != input.Job.PublishMetadataJSON {
		return fmt.Errorf("%w: claim job does not match upload session intent", intake.ErrInvalid)
	}
	if input.Source.Format != session.Intent.Format {
		return fmt.Errorf("%w: claim source does not match upload session intent", intake.ErrInvalid)
	}

	return nil
}

func mapIntakeRqliteConflict(err error, message string) error {
	if err == nil {
		return nil
	}

	var statementErr statementError
	if errors.As(err, &statementErr) && isConflictStatementError(statementErr.message) {
		return fmt.Errorf("%w: %s: %w", intake.ErrConflict, message, err)
	}

	return err
}
