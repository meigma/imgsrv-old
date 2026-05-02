package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const publicationJobColumns = `
	id, state, progress_percent, release_name, version, os, architecture, variant, format, staging_path,
	publish_metadata_json, image_variant_id, image_format_id, failure_message, created_at, updated_at,
	started_at, finished_at
`

// CreatePublicationJob creates a durable received publication job.
func (store *Store) CreatePublicationJob(
	ctx context.Context,
	input catalog.CreatePublicationJobInput,
) (catalog.PublicationJob, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	active, err := activePublicationExists(ctx, store.db, input.Identity, input.Format)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if active {
		return catalog.PublicationJob{}, fmt.Errorf("%w: %s/%s/%s/%s/%s/%s",
			catalog.ErrActivePublication,
			input.Identity.ReleaseName,
			input.Identity.Version,
			input.Identity.OS,
			input.Identity.Architecture,
			input.Identity.Variant,
			input.Format,
		)
	}

	_, err = store.db.ExecContext(ctx, `
			INSERT INTO publication_jobs (
				id, state, progress_percent, release_name, version, os, architecture, variant, format, staging_path,
				publish_metadata_json, created_at, updated_at
			)
			VALUES (?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
		input.ID,
		catalog.JobReceived,
		input.Identity.ReleaseName,
		input.Identity.Version,
		input.Identity.OS,
		input.Identity.Architecture,
		input.Identity.Variant,
		input.Format,
		input.StagingPath,
		input.PublishMetadataJSON,
		formatTimestamp(input.CreatedAt),
		formatTimestamp(input.CreatedAt),
	)
	if err != nil {
		return catalog.PublicationJob{}, fmt.Errorf("%w: create publication job: %w", catalog.ErrConflict, err)
	}

	return store.GetPublicationJob(ctx, input.ID)
}

// RecordJobUpload records a staged upload for a publication job.
func (store *Store) RecordJobUpload(
	ctx context.Context,
	input catalog.RecordJobUploadInput,
) (catalog.JobUpload, error) {
	if err := input.Validate(); err != nil {
		return catalog.JobUpload{}, err
	}

	result, err := store.db.ExecContext(ctx, `
		INSERT INTO publication_job_uploads (
			job_id, format, source_filename, staging_path, source_sha256, size_bytes
		)
		SELECT id, ?, ?, ?, ?, ?
		FROM publication_jobs
		WHERE id = ?
			AND format = ?
			AND state NOT IN ('published', 'failed')
	`,
		input.Upload.Format,
		input.Upload.SourceFilename,
		input.Upload.StagingPath,
		input.Upload.SourceSHA256.String(),
		input.Upload.SizeBytes,
		input.JobID,
		input.Upload.Format,
	)
	if err != nil {
		return catalog.JobUpload{}, fmt.Errorf("%w: record job upload: %w", catalog.ErrConflict, err)
	}
	if err := requireUploadRecorded(ctx, store, result, input.JobID); err != nil {
		return catalog.JobUpload{}, err
	}

	return input.Upload, nil
}

// GetPublicationJob returns a publication job by ID.
func (store *Store) GetPublicationJob(ctx context.Context, id catalog.JobID) (catalog.PublicationJob, error) {
	if err := id.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	return getPublicationJob(ctx, store.db, id)
}

// SetPublicationJobState updates the durable state and progress for a publication job.
func (store *Store) SetPublicationJobState(
	ctx context.Context,
	input catalog.SetPublicationJobStateInput,
) (catalog.PublicationJob, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	result, err := store.db.ExecContext(ctx, `
		UPDATE publication_jobs
		SET
			state = ?,
			progress_percent = ?,
			updated_at = ?,
			started_at = COALESCE(?, started_at),
			finished_at = COALESCE(?, finished_at)
		WHERE id = ?
			AND state NOT IN ('published', 'failed')
	`,
		input.State,
		input.ProgressPercent,
		formatTimestamp(input.UpdatedAt),
		formatOptionalTimestamp(input.StartedAt),
		formatOptionalTimestamp(input.FinishedAt),
		input.ID,
	)
	if err != nil {
		return catalog.PublicationJob{}, fmt.Errorf("update publication job state: %w", err)
	}
	if err := requireAffected(result, "publication job"); err != nil {
		existing, getErr := store.GetPublicationJob(ctx, input.ID)
		if getErr != nil {
			return catalog.PublicationJob{}, err
		}
		if publicationJobTerminal(existing.State) {
			return catalog.PublicationJob{}, fmt.Errorf(
				"%w: publication job %q is already terminal",
				catalog.ErrConflict,
				input.ID,
			)
		}

		return catalog.PublicationJob{}, err
	}

	return store.GetPublicationJob(ctx, input.ID)
}

// FailPublicationJob marks a publication job failed with a caller-facing failure message.
func (store *Store) FailPublicationJob(
	ctx context.Context,
	input catalog.FailPublicationJobInput,
) (catalog.PublicationJob, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	result, err := store.db.ExecContext(ctx, `
		UPDATE publication_jobs
		SET
			state = ?,
			failure_message = ?,
			updated_at = ?,
			finished_at = ?
		WHERE id = ?
			AND state NOT IN ('published', 'failed')
	`,
		catalog.JobFailed,
		input.FailureMessage,
		formatTimestamp(input.FailedAt),
		formatTimestamp(input.FailedAt),
		input.ID,
	)
	if err != nil {
		return catalog.PublicationJob{}, fmt.Errorf("fail publication job: %w", err)
	}
	if err := requireAffected(result, "publication job"); err != nil {
		existing, getErr := store.GetPublicationJob(ctx, input.ID)
		if getErr != nil {
			return catalog.PublicationJob{}, err
		}
		if publicationJobTerminal(existing.State) {
			return catalog.PublicationJob{}, fmt.Errorf(
				"%w: publication job %q is already terminal",
				catalog.ErrConflict,
				input.ID,
			)
		}

		return catalog.PublicationJob{}, err
	}

	return store.GetPublicationJob(ctx, input.ID)
}

// ListIncompletePublicationJobs returns unfinished jobs in creation order.
func (store *Store) ListIncompletePublicationJobs(ctx context.Context) ([]catalog.PublicationJob, error) {
	rows, err := store.db.QueryContext(ctx, `
		SELECT `+publicationJobColumns+`
		FROM publication_jobs
		WHERE state IN ('received', 'validating', 'packaging', 'publishing')
		ORDER BY created_at, id
	`)
	if err != nil {
		return nil, fmt.Errorf("list incomplete publication jobs: %w", err)
	}
	defer rows.Close()

	var jobs []catalog.PublicationJob
	for rows.Next() {
		job, err := scanPublicationJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list incomplete publication jobs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close incomplete publication jobs rows: %w", err)
	}
	for index := range jobs {
		uploads, err := listJobUploads(ctx, store.db, jobs[index].ID)
		if err != nil {
			return nil, err
		}
		jobs[index].Uploads = uploads
	}

	return jobs, nil
}

func getPublicationJob(ctx context.Context, q queryer, id catalog.JobID) (catalog.PublicationJob, error) {
	row := q.QueryRowContext(ctx, `
		SELECT `+publicationJobColumns+`
		FROM publication_jobs
		WHERE id = ?
	`, id)

	job, err := scanPublicationJob(row)
	if err != nil {
		return catalog.PublicationJob{}, mapNotFound(err, "publication job")
	}

	uploads, err := listJobUploads(ctx, q, id)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	job.Uploads = uploads

	return job, nil
}

func publicationJobTerminal(state catalog.JobState) bool {
	return state == catalog.JobPublished || state == catalog.JobFailed
}

func requireUploadRecorded(ctx context.Context, store *Store, result sql.Result, jobID catalog.JobID) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read affected rows: %w", err)
	}
	if affected > 0 {
		return nil
	}

	existing, err := store.GetPublicationJob(ctx, jobID)
	if err != nil {
		return err
	}
	if publicationJobTerminal(existing.State) {
		return fmt.Errorf("%w: publication job %q is already terminal", catalog.ErrConflict, jobID)
	}

	return fmt.Errorf("%w: publication job", catalog.ErrNotFound)
}

func scanPublicationJob(scanner rowScanner) (catalog.PublicationJob, error) {
	var job catalog.PublicationJob
	var variantID sql.NullString
	var formatID sql.NullString
	var failureMessage sql.NullString
	var createdAt string
	var updatedAt string
	var startedAt sql.NullString
	var finishedAt sql.NullString

	err := scanner.Scan(
		&job.ID,
		&job.State,
		&job.ProgressPercent,
		&job.Identity.ReleaseName,
		&job.Identity.Version,
		&job.Identity.OS,
		&job.Identity.Architecture,
		&job.Identity.Variant,
		&job.Format,
		&job.StagingPath,
		&job.PublishMetadataJSON,
		&variantID,
		&formatID,
		&failureMessage,
		&createdAt,
		&updatedAt,
		&startedAt,
		&finishedAt,
	)
	if err != nil {
		return catalog.PublicationJob{}, err
	}

	job.ImageVariantID = catalog.ImageVariantID(emptyWhenNull(variantID))
	job.ImageFormatID = catalog.ImageVariantFormatID(emptyWhenNull(formatID))
	job.FailureMessage = emptyWhenNull(failureMessage)
	job.CreatedAt, err = parseTimestamp(createdAt)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	job.UpdatedAt, err = parseTimestamp(updatedAt)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	parsedStartedAt, ok, err := parseOptionalTimestamp(startedAt)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if ok {
		job.StartedAt = &parsedStartedAt
	}
	parsedFinishedAt, ok, err := parseOptionalTimestamp(finishedAt)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if ok {
		job.FinishedAt = &parsedFinishedAt
	}

	return job, nil
}

func listJobUploads(ctx context.Context, q queryer, id catalog.JobID) ([]catalog.JobUpload, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT format, source_filename, staging_path, source_sha256, size_bytes
		FROM publication_job_uploads
		WHERE job_id = ?
		ORDER BY format
	`, id)
	if err != nil {
		return nil, fmt.Errorf("list job uploads: %w", err)
	}
	defer rows.Close()

	var uploads []catalog.JobUpload
	for rows.Next() {
		var upload catalog.JobUpload
		var sourceSHA256 string
		if err := rows.Scan(
			&upload.Format,
			&upload.SourceFilename,
			&upload.StagingPath,
			&sourceSHA256,
			&upload.SizeBytes,
		); err != nil {
			return nil, fmt.Errorf("scan job upload: %w", err)
		}
		digest, err := cas.ParseSHA256Digest(sourceSHA256)
		if err != nil {
			return nil, fmt.Errorf("parse job upload source digest: %w", err)
		}
		upload.SourceSHA256 = digest
		uploads = append(uploads, upload)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list job uploads: %w", err)
	}

	return uploads, nil
}

func activePublicationExists(
	ctx context.Context,
	q queryer,
	identity catalog.VariantIdentity,
	format catalog.ImageFormat,
) (bool, error) {
	var count int
	err := q.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM publication_jobs
		WHERE
				release_name = ?
				AND version = ?
				AND os = ?
				AND architecture = ?
				AND variant = ?
				AND format = ?
				AND state IN ('received', 'validating', 'packaging', 'publishing')
		`,
		identity.ReleaseName,
		identity.Version,
		identity.OS,
		identity.Architecture,
		identity.Variant,
		format,
	).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("check active publication: %w", err)
	}

	return count > 0, nil
}

func requireAffected(result sql.Result, resource string) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read affected rows: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: %s", catalog.ErrNotFound, resource)
	}

	return nil
}
