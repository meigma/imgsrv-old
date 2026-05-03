package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/meigma/imgsrv/internal/catalog"
	"github.com/meigma/imgsrv/internal/intake"
)

const uploadSessionColumns = `
	id, backend_kind, backend_id, state,
	release_name, version, os, architecture, variant, format, publish_metadata_json,
	expires_at, job_id, created_at, updated_at
`

// CreateUploadSession creates durable upload-session state.
func (store *Store) CreateUploadSession(
	ctx context.Context,
	input intake.CreateUploadSessionInput,
) (intake.UploadSession, error) {
	if err := input.Validate(); err != nil {
		return intake.UploadSession{}, err
	}

	_, err := store.db.ExecContext(ctx, `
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
	)
	if err != nil {
		return intake.UploadSession{}, fmt.Errorf("%w: create upload session: %w", intake.ErrConflict, err)
	}

	return getUploadSession(ctx, store.db, input.ID)
}

// GetUploadSession returns durable upload-session state.
func (store *Store) GetUploadSession(
	ctx context.Context,
	id intake.UploadSessionID,
) (intake.UploadSession, error) {
	if err := id.Validate(); err != nil {
		return intake.UploadSession{}, err
	}

	return getUploadSession(ctx, store.db, id)
}

// MarkUploadSessionFinished marks a backend upload complete.
func (store *Store) MarkUploadSessionFinished(
	ctx context.Context,
	input intake.MarkUploadSessionFinishedInput,
) (intake.UploadSession, error) {
	if err := input.Validate(); err != nil {
		return intake.UploadSession{}, err
	}

	result, err := store.db.ExecContext(ctx, `
		UPDATE upload_sessions
		SET state = ?, updated_at = ?
		WHERE id = ?
			AND state IN ('uploading', 'finished_unclaimed')
	`,
		intake.UploadSessionFinishedUnclaimed,
		formatTimestamp(input.FinishedAt),
		input.ID,
	)
	if err != nil {
		return intake.UploadSession{}, fmt.Errorf("mark upload session finished: %w", err)
	}
	if err := requireUploadSessionAffected(ctx, store.db, result, input.ID, "mark finished"); err != nil {
		return intake.UploadSession{}, err
	}

	return getUploadSession(ctx, store.db, input.ID)
}

// BeginUploadSessionClaim marks an upload session as being claimed.
func (store *Store) BeginUploadSessionClaim(
	ctx context.Context,
	input intake.BeginUploadSessionClaimInput,
) (intake.UploadSession, error) {
	if err := input.Validate(); err != nil {
		return intake.UploadSession{}, err
	}

	result, err := store.db.ExecContext(ctx, `
		UPDATE upload_sessions
		SET state = ?, updated_at = ?
		WHERE id = ?
			AND state IN ('finished_unclaimed', 'claiming')
	`,
		intake.UploadSessionClaiming,
		formatTimestamp(input.ClaimingAt),
		input.ID,
	)
	if err != nil {
		return intake.UploadSession{}, fmt.Errorf("begin upload session claim: %w", err)
	}
	if err := requireUploadSessionAffected(ctx, store.db, result, input.ID, "begin claim"); err != nil {
		return intake.UploadSession{}, err
	}

	return getUploadSession(ctx, store.db, input.ID)
}

// ClaimUploadSessionWithJobAndSource creates a queued job/source and marks the upload session claimed atomically.
func (store *Store) ClaimUploadSessionWithJobAndSource(
	ctx context.Context,
	input intake.ClaimUploadSessionWithJobAndSourceInput,
) (catalog.PublicationJob, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	activeKey := input.Job.ActiveKey()
	var job catalog.PublicationJob
	err := store.withTx(ctx, func(tx *transaction) error {
		session, err := getUploadSession(ctx, tx, input.SessionID)
		if err != nil {
			return err
		}
		if claimErr := ensureUploadSessionClaimable(session, input); claimErr != nil {
			return claimErr
		}

		if insertErr := insertClaimedPublication(ctx, tx, input, activeKey); insertErr != nil {
			return insertErr
		}

		result, err := tx.ExecContext(ctx, `
			UPDATE upload_sessions
			SET state = ?, job_id = ?, updated_at = ?
			WHERE id = ?
				AND state = 'claiming'
		`,
			intake.UploadSessionClaimed,
			input.Job.ID,
			formatTimestamp(input.ClaimedAt),
			input.SessionID,
		)
		if err != nil {
			return fmt.Errorf("claim upload session: %w", err)
		}
		if affectErr := requireAffected(result, "upload session"); affectErr != nil {
			return fmt.Errorf("%w: upload session %q is not claiming", intake.ErrConflict, input.SessionID)
		}

		var getErr error
		job, getErr = getPublicationJob(ctx, tx, input.Job.ID)

		return getErr
	})
	if err != nil {
		return catalog.PublicationJob{}, err
	}

	return job, nil
}

func insertClaimedPublication(
	ctx context.Context,
	tx *transaction,
	input intake.ClaimUploadSessionWithJobAndSourceInput,
	activeKey string,
) error {
	if err := insertJob(ctx, tx, catalog.Job{
		ID:              input.Job.ID,
		Kind:            catalog.JobKindPublication,
		State:           catalog.JobQueued,
		Phase:           catalog.JobPhaseReceived,
		ProgressPercent: 0,
		ActiveKey:       activeKey,
		CreatedAt:       input.Job.CreatedAt,
		UpdatedAt:       input.Job.CreatedAt,
	}); err != nil {
		if activePublicationConflict(err) {
			return activePublicationError(input.Job.Identity, input.Job.Format)
		}

		return err
	}
	if err := insertPublicationJobDetail(ctx, tx, input.Job); err != nil {
		return err
	}
	if err := insertPublicationSourceArtifactRow(ctx, tx, input.Job.ID, input.Source); err != nil {
		return err
	}

	return nil
}

// AbandonUploadSession marks an incomplete upload session abandoned.
func (store *Store) AbandonUploadSession(
	ctx context.Context,
	input intake.AbandonUploadSessionInput,
) (intake.UploadSession, error) {
	if err := input.Validate(); err != nil {
		return intake.UploadSession{}, err
	}

	result, err := store.db.ExecContext(ctx, `
		UPDATE upload_sessions
		SET state = ?, updated_at = ?
		WHERE id = ?
			AND state IN ('uploading', 'finished_unclaimed', 'claiming', 'abandoned')
	`,
		intake.UploadSessionAbandoned,
		formatTimestamp(input.AbandonedAt),
		input.ID,
	)
	if err != nil {
		return intake.UploadSession{}, fmt.Errorf("abandon upload session: %w", err)
	}
	if err := requireUploadSessionAffected(ctx, store.db, result, input.ID, "abandon"); err != nil {
		return intake.UploadSession{}, err
	}

	return getUploadSession(ctx, store.db, input.ID)
}

// ListReconcilableUploadSessions returns sessions that need recovery work.
func (store *Store) ListReconcilableUploadSessions(
	ctx context.Context,
	now time.Time,
) ([]intake.UploadSession, error) {
	if now.IsZero() {
		return nil, fmt.Errorf("%w: now is required", intake.ErrInvalid)
	}

	rows, err := store.db.QueryContext(ctx, `
		SELECT `+uploadSessionColumns+`
		FROM upload_sessions
		WHERE state IN ('finished_unclaimed', 'claiming')
			OR (state = 'uploading' AND backend_kind = 'tus')
			OR (state = 'uploading' AND expires_at::timestamptz <= ?::timestamptz)
		ORDER BY created_at::timestamptz, id
	`, formatTimestamp(now))
	if err != nil {
		return nil, fmt.Errorf("list reconcilable upload sessions: %w", err)
	}
	defer rows.Close()

	var sessions []intake.UploadSession
	for rows.Next() {
		session, err := scanUploadSession(rows)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list reconcilable upload sessions: %w", err)
	}

	return sessions, nil
}

func getUploadSession(ctx context.Context, q queryer, id intake.UploadSessionID) (intake.UploadSession, error) {
	row := q.QueryRowContext(ctx, `
		SELECT `+uploadSessionColumns+`
		FROM upload_sessions
		WHERE id = ?
	`, id)

	session, err := scanUploadSession(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return intake.UploadSession{}, fmt.Errorf("%w: upload session", intake.ErrNotFound)
		}

		return intake.UploadSession{}, err
	}

	return session, nil
}

func scanUploadSession(scanner rowScanner) (intake.UploadSession, error) {
	var session intake.UploadSession
	var expiresAt string
	var createdAt string
	var updatedAt string
	var jobID sql.NullString

	err := scanner.Scan(
		&session.ID,
		&session.BackendRef.Kind,
		&session.BackendRef.ID,
		&session.State,
		&session.Intent.Identity.ReleaseName,
		&session.Intent.Identity.Version,
		&session.Intent.Identity.OS,
		&session.Intent.Identity.Architecture,
		&session.Intent.Identity.Variant,
		&session.Intent.Format,
		&session.Intent.PublishMetadataJSON,
		&expiresAt,
		&jobID,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		return intake.UploadSession{}, err
	}
	parsedExpiresAt, err := parseTimestamp(expiresAt)
	if err != nil {
		return intake.UploadSession{}, err
	}
	session.ExpiresAt = parsedExpiresAt
	session.JobID = catalog.JobID(emptyWhenNull(jobID))

	return session, nil
}

func requireUploadSessionAffected(
	ctx context.Context,
	q queryer,
	result sql.Result,
	id intake.UploadSessionID,
	action string,
) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read affected rows: %w", err)
	}
	if affected > 0 {
		return nil
	}

	existing, err := getUploadSession(ctx, q, id)
	if err != nil {
		return err
	}
	if existing.State == intake.UploadSessionClaimed || existing.State == intake.UploadSessionAbandoned {
		return fmt.Errorf("%w: upload session %q cannot %s from state %q",
			intake.ErrConflict,
			id,
			action,
			existing.State,
		)
	}

	return fmt.Errorf("%w: upload session %q cannot %s from state %q",
		intake.ErrConflict,
		id,
		action,
		existing.State,
	)
}

func ensureUploadSessionClaimable(
	session intake.UploadSession,
	input intake.ClaimUploadSessionWithJobAndSourceInput,
) error {
	if session.State != intake.UploadSessionClaiming {
		return fmt.Errorf("%w: upload session %q is not claiming", intake.ErrConflict, input.SessionID)
	}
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
