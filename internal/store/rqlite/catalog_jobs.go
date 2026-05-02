package rqlite

import (
	"context"
	"errors"
	"fmt"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const publicationJobColumns = `
	id, state, progress_percent, release_name, version, os, architecture, variant, format, staging_path,
	publish_metadata_json, image_variant_id, image_format_id, failure_message, created_at, updated_at,
	started_at, finished_at
`

const publicationJobSelectColumns = `
	publication_jobs.id AS id,
	publication_jobs.state AS state,
	publication_jobs.progress_percent AS progress_percent,
	publication_jobs.release_name AS release_name,
	publication_jobs.version AS version,
	publication_jobs.os AS os,
	publication_jobs.architecture AS architecture,
	publication_jobs.variant AS variant,
	publication_jobs.format AS format,
	publication_jobs.staging_path AS staging_path,
	publication_jobs.publish_metadata_json AS publish_metadata_json,
	publication_jobs.image_variant_id AS image_variant_id,
	publication_jobs.image_format_id AS image_format_id,
	publication_jobs.failure_message AS failure_message,
	publication_jobs.created_at AS created_at,
	publication_jobs.updated_at AS updated_at,
	publication_jobs.started_at AS started_at,
	publication_jobs.finished_at AS finished_at
`

// CreatePublicationJob creates a durable received publication job.
func (store *Store) CreatePublicationJob(
	ctx context.Context,
	input catalog.CreatePublicationJobInput,
) (catalog.PublicationJob, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	active, err := store.activePublicationExists(ctx, input.Identity, input.Format)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if active {
		return catalog.PublicationJob{}, activePublicationError(input.Identity, input.Format)
	}

	_, err = store.client.execute(ctx, false, []statement{sqlStatement(`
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
	)})
	if err != nil {
		activeErr, activeCheckErr := store.activePublicationExists(ctx, input.Identity, input.Format)
		if activeCheckErr == nil && activeErr {
			return catalog.PublicationJob{}, activePublicationError(input.Identity, input.Format)
		}

		return catalog.PublicationJob{}, mapRqliteConflict(err, "create publication job")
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

	results, err := store.client.execute(ctx, false, []statement{sqlStatement(`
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
	)})
	if err != nil {
		return catalog.JobUpload{}, mapRqliteConflict(err, "record job upload")
	}
	if err := store.requireUploadRecorded(ctx, results[0], input.JobID); err != nil {
		return catalog.JobUpload{}, err
	}

	return input.Upload, nil
}

// GetPublicationJob returns a publication job by ID.
func (store *Store) GetPublicationJob(ctx context.Context, id catalog.JobID) (catalog.PublicationJob, error) {
	if err := id.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	return store.getPublicationJob(ctx, id)
}

// SetPublicationJobState updates the durable state and progress for a publication job.
func (store *Store) SetPublicationJobState(
	ctx context.Context,
	input catalog.SetPublicationJobStateInput,
) (catalog.PublicationJob, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	results, err := store.client.execute(ctx, false, []statement{sqlStatement(`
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
	)})
	if err != nil {
		return catalog.PublicationJob{}, fmt.Errorf("update publication job state: %w", err)
	}
	if err := store.requireAffected(ctx, results[0], input.ID, "publication job"); err != nil {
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

	results, err := store.client.execute(ctx, false, []statement{sqlStatement(`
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
	)})
	if err != nil {
		return catalog.PublicationJob{}, fmt.Errorf("fail publication job: %w", err)
	}
	if err := store.requireAffected(ctx, results[0], input.ID, "publication job"); err != nil {
		return catalog.PublicationJob{}, err
	}

	return store.GetPublicationJob(ctx, input.ID)
}

// ListIncompletePublicationJobs returns unfinished jobs in creation order.
func (store *Store) ListIncompletePublicationJobs(ctx context.Context) ([]catalog.PublicationJob, error) {
	rows, err := store.client.queryWeak(ctx, `
		SELECT `+publicationJobSelectColumns+`
		FROM publication_jobs
		WHERE publication_jobs.state IN ('received', 'validating', 'packaging', 'publishing')
		ORDER BY publication_jobs.created_at, publication_jobs.id
	`)
	if err != nil {
		return nil, fmt.Errorf("list incomplete publication jobs: %w", err)
	}

	jobs := make([]catalog.PublicationJob, 0, len(rows))
	for _, row := range rows {
		job, err := scanPublicationJob(row)
		if err != nil {
			return nil, err
		}
		uploads, err := store.listJobUploads(ctx, job.ID)
		if err != nil {
			return nil, err
		}
		job.Uploads = uploads
		jobs = append(jobs, job)
	}

	return jobs, nil
}

func (store *Store) getPublicationJob(ctx context.Context, id catalog.JobID) (catalog.PublicationJob, error) {
	rows, err := store.client.query(ctx, `
		SELECT `+publicationJobColumns+`
		FROM publication_jobs
		WHERE id = ?
	`, id)
	if err != nil {
		return catalog.PublicationJob{}, fmt.Errorf("get publication job: %w", err)
	}
	if len(rows) == 0 {
		return catalog.PublicationJob{}, fmt.Errorf("%w: publication job", catalog.ErrNotFound)
	}

	job, err := scanPublicationJob(rows[0])
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	uploads, err := store.listJobUploads(ctx, id)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	job.Uploads = uploads

	return job, nil
}

//nolint:funlen // Scanning persisted job columns explicitly keeps column mapping auditable.
func scanPublicationJob(row map[string]any) (catalog.PublicationJob, error) {
	var job catalog.PublicationJob
	var err error

	if job.ID, err = jobIDValue(row, "id"); err != nil {
		return catalog.PublicationJob{}, err
	}
	state, err := stringValue(row, "state")
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	job.State = catalog.JobState(state)
	if job.ProgressPercent, err = intValue(row, "progress_percent"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if job.Identity.ReleaseName, err = stringValue(row, "release_name"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if job.Identity.Version, err = stringValue(row, "version"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if job.Identity.OS, err = stringValue(row, "os"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if job.Identity.Architecture, err = stringValue(row, "architecture"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if job.Identity.Variant, err = stringValue(row, "variant"); err != nil {
		return catalog.PublicationJob{}, err
	}
	format, err := stringValue(row, "format")
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	job.Format = catalog.ImageFormat(format)
	if job.StagingPath, err = stringValue(row, "staging_path"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if job.PublishMetadataJSON, err = stringValue(row, "publish_metadata_json"); err != nil {
		return catalog.PublicationJob{}, err
	}
	imageID, err := optionalStringValue(row, "image_variant_id")
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	job.ImageVariantID = catalog.ImageVariantID(imageID)
	formatID, err := optionalStringValue(row, "image_format_id")
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	job.ImageFormatID = catalog.ImageVariantFormatID(formatID)
	if job.FailureMessage, err = optionalStringValue(row, "failure_message"); err != nil {
		return catalog.PublicationJob{}, err
	}
	createdAt, err := stringValue(row, "created_at")
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if job.CreatedAt, err = parseTimestamp(createdAt); err != nil {
		return catalog.PublicationJob{}, err
	}
	updatedAt, err := stringValue(row, "updated_at")
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if job.UpdatedAt, err = parseTimestamp(updatedAt); err != nil {
		return catalog.PublicationJob{}, err
	}
	if job.StartedAt, err = optionalTimestampValue(row, "started_at"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if job.FinishedAt, err = optionalTimestampValue(row, "finished_at"); err != nil {
		return catalog.PublicationJob{}, err
	}

	return job, nil
}

func (store *Store) listJobUploads(ctx context.Context, id catalog.JobID) ([]catalog.JobUpload, error) {
	rows, err := store.client.query(ctx, `
		SELECT format, source_filename, staging_path, source_sha256, size_bytes
		FROM publication_job_uploads
		WHERE job_id = ?
		ORDER BY format
	`, id)
	if err != nil {
		return nil, fmt.Errorf("list job uploads: %w", err)
	}

	uploads := make([]catalog.JobUpload, 0, len(rows))
	for _, row := range rows {
		upload, err := scanJobUpload(row)
		if err != nil {
			return nil, err
		}
		uploads = append(uploads, upload)
	}

	return uploads, nil
}

func scanJobUpload(row map[string]any) (catalog.JobUpload, error) {
	var upload catalog.JobUpload
	var err error

	format, err := stringValue(row, "format")
	if err != nil {
		return catalog.JobUpload{}, err
	}
	upload.Format = catalog.ImageFormat(format)
	if upload.SourceFilename, err = stringValue(row, "source_filename"); err != nil {
		return catalog.JobUpload{}, err
	}
	if upload.StagingPath, err = stringValue(row, "staging_path"); err != nil {
		return catalog.JobUpload{}, err
	}
	sourceSHA256, err := stringValue(row, "source_sha256")
	if err != nil {
		return catalog.JobUpload{}, err
	}
	upload.SourceSHA256, err = cas.ParseSHA256Digest(sourceSHA256)
	if err != nil {
		return catalog.JobUpload{}, fmt.Errorf("parse job upload source digest: %w", err)
	}
	if upload.SizeBytes, err = int64Value(row, "size_bytes"); err != nil {
		return catalog.JobUpload{}, err
	}

	return upload, nil
}

func (store *Store) activePublicationExists(
	ctx context.Context,
	identity catalog.VariantIdentity,
	format catalog.ImageFormat,
) (bool, error) {
	rows, err := store.client.query(ctx, `
		SELECT COUNT(*) AS count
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
	)
	if err != nil {
		return false, fmt.Errorf("check active publication: %w", err)
	}
	if len(rows) == 0 {
		return false, nil
	}

	count, err := int64Value(rows[0], "count")
	if err != nil {
		return false, err
	}

	return count > 0, nil
}

func activePublicationError(identity catalog.VariantIdentity, format catalog.ImageFormat) error {
	return fmt.Errorf("%w: %s/%s/%s/%s/%s/%s",
		catalog.ErrActivePublication,
		identity.ReleaseName,
		identity.Version,
		identity.OS,
		identity.Architecture,
		identity.Variant,
		format,
	)
}

func (store *Store) requireUploadRecorded(ctx context.Context, result result, jobID catalog.JobID) error {
	affected, err := resultRowsAffected(result)
	if err != nil {
		return err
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

func (store *Store) requireAffected(
	ctx context.Context,
	result result,
	id catalog.JobID,
	resource string,
) error {
	affected, err := resultRowsAffected(result)
	if err != nil {
		return err
	}
	if affected > 0 {
		return nil
	}

	existing, getErr := store.GetPublicationJob(ctx, id)
	if getErr != nil {
		if errors.Is(getErr, catalog.ErrNotFound) {
			return fmt.Errorf("%w: %s", catalog.ErrNotFound, resource)
		}
		return getErr
	}
	if publicationJobTerminal(existing.State) {
		return fmt.Errorf("%w: publication job %q is already terminal", catalog.ErrConflict, id)
	}

	return fmt.Errorf("%w: %s", catalog.ErrNotFound, resource)
}

func publicationJobTerminal(state catalog.JobState) bool {
	return state == catalog.JobPublished || state == catalog.JobFailed
}

func jobIDValue(row map[string]any, column string) (catalog.JobID, error) {
	value, err := stringValue(row, column)
	if err != nil {
		return "", err
	}

	return catalog.JobID(value), nil
}
