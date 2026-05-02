package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const jobColumns = `
	id, kind, state, phase, progress_percent, active_key, staging_path,
	failure_message, created_at, updated_at, started_at, finished_at
`

const publicationJobColumns = `
	jobs.id, jobs.kind, jobs.state, jobs.phase, jobs.progress_percent, jobs.active_key, jobs.staging_path,
	jobs.failure_message, jobs.created_at, jobs.updated_at, jobs.started_at, jobs.finished_at,
	publication_jobs.release_name, publication_jobs.version, publication_jobs.os, publication_jobs.architecture,
	publication_jobs.variant, publication_jobs.format, publication_jobs.publish_metadata_json,
	publication_jobs.image_variant_id, publication_jobs.image_format_id
`

// CreatePublicationJob creates a durable queued publication job.
func (store *Store) CreatePublicationJob(
	ctx context.Context,
	input catalog.CreatePublicationJobInput,
) (catalog.PublicationJob, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	activeKey := input.ActiveKey()
	var job catalog.PublicationJob
	err := store.withTx(ctx, func(tx *sql.Tx) error {
		if err := insertJob(ctx, tx, catalog.Job{
			ID:              input.ID,
			Kind:            catalog.JobKindPublication,
			State:           catalog.JobQueued,
			Phase:           catalog.JobPhaseReceived,
			ProgressPercent: 0,
			ActiveKey:       activeKey,
			StagingPath:     input.StagingPath,
			CreatedAt:       input.CreatedAt,
			UpdatedAt:       input.CreatedAt,
		}); err != nil {
			if activePublicationExistsOnConflict(ctx, tx, activeKey) {
				return activePublicationError(input.Identity, input.Format)
			}

			return err
		}

		if err := insertPublicationJobDetail(ctx, tx, input); err != nil {
			return err
		}

		var getErr error
		job, getErr = getPublicationJob(ctx, tx, input.ID)

		return getErr
	})
	if err != nil {
		return catalog.PublicationJob{}, err
	}

	return job, nil
}

// CreatePublicationJobWithUpload creates a queued publication job and records its accepted upload atomically.
func (store *Store) CreatePublicationJobWithUpload(
	ctx context.Context,
	input catalog.CreatePublicationJobWithUploadInput,
) (catalog.PublicationJob, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	activeKey := input.Job.ActiveKey()
	var job catalog.PublicationJob
	err := store.withTx(ctx, func(tx *sql.Tx) error {
		if err := insertJob(ctx, tx, catalog.Job{
			ID:              input.Job.ID,
			Kind:            catalog.JobKindPublication,
			State:           catalog.JobQueued,
			Phase:           catalog.JobPhaseReceived,
			ProgressPercent: 0,
			ActiveKey:       activeKey,
			StagingPath:     input.Job.StagingPath,
			CreatedAt:       input.Job.CreatedAt,
			UpdatedAt:       input.Job.CreatedAt,
		}); err != nil {
			if activePublicationExistsOnConflict(ctx, tx, activeKey) {
				return activePublicationError(input.Job.Identity, input.Job.Format)
			}

			return err
		}

		if err := insertPublicationJobDetail(ctx, tx, input.Job); err != nil {
			return err
		}
		if err := insertPublicationJobUploadRow(ctx, tx, input.Job.ID, input.Upload); err != nil {
			return err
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

// RecordPublicationJobUpload records a staged upload for a publication job.
func (store *Store) RecordPublicationJobUpload(
	ctx context.Context,
	input catalog.RecordPublicationJobUploadInput,
) (catalog.PublicationJobUpload, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJobUpload{}, err
	}

	result, err := store.db.ExecContext(ctx, `
		INSERT INTO publication_job_uploads (
			job_id, format, source_filename, staging_path, source_sha256, size_bytes
		)
		SELECT publication_jobs.job_id, ?, ?, ?, ?, ?
		FROM publication_jobs
		JOIN jobs ON jobs.id = publication_jobs.job_id
		WHERE publication_jobs.job_id = ?
			AND publication_jobs.format = ?
			AND jobs.state NOT IN ('succeeded', 'failed')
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
		return catalog.PublicationJobUpload{}, fmt.Errorf(
			"%w: record publication job upload: %w",
			catalog.ErrConflict,
			err,
		)
	}
	if err := requireUploadRecorded(ctx, store, result, input.JobID); err != nil {
		return catalog.PublicationJobUpload{}, err
	}

	return input.Upload, nil
}

// GetJob returns a generic job by ID.
func (store *Store) GetJob(ctx context.Context, id catalog.JobID) (catalog.Job, error) {
	if err := id.Validate(); err != nil {
		return catalog.Job{}, err
	}

	return getJob(ctx, store.db, id)
}

// GetPublicationJob returns a publication job by ID.
func (store *Store) GetPublicationJob(ctx context.Context, id catalog.JobID) (catalog.PublicationJob, error) {
	if err := id.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	return getPublicationJob(ctx, store.db, id)
}

// SetJobState updates the durable state and progress for a job.
func (store *Store) SetJobState(
	ctx context.Context,
	input catalog.SetJobStateInput,
) (catalog.Job, error) {
	if err := input.Validate(); err != nil {
		return catalog.Job{}, err
	}

	result, err := store.db.ExecContext(ctx, `
		UPDATE jobs
		SET
			state = ?,
			phase = ?,
			progress_percent = ?,
			updated_at = ?,
			started_at = COALESCE(?, started_at),
			finished_at = COALESCE(?, finished_at)
		WHERE id = ?
			AND state NOT IN ('succeeded', 'failed')
	`,
		input.State,
		input.Phase,
		input.ProgressPercent,
		formatTimestamp(input.UpdatedAt),
		formatOptionalTimestamp(input.StartedAt),
		formatOptionalTimestamp(input.FinishedAt),
		input.ID,
	)
	if err != nil {
		return catalog.Job{}, fmt.Errorf("update job state: %w", err)
	}
	if err := requireAffected(result, "job"); err != nil {
		existing, getErr := store.GetJob(ctx, input.ID)
		if getErr != nil {
			return catalog.Job{}, err
		}
		if jobTerminal(existing.State) {
			return catalog.Job{}, fmt.Errorf("%w: job %q is already terminal", catalog.ErrConflict, input.ID)
		}

		return catalog.Job{}, err
	}

	return store.GetJob(ctx, input.ID)
}

// FailJob marks a job failed with a caller-facing failure message.
func (store *Store) FailJob(ctx context.Context, input catalog.FailJobInput) (catalog.Job, error) {
	if err := input.Validate(); err != nil {
		return catalog.Job{}, err
	}

	result, err := store.db.ExecContext(ctx, `
		UPDATE jobs
		SET
			state = ?,
			failure_message = ?,
			updated_at = ?,
			finished_at = ?
		WHERE id = ?
			AND state NOT IN ('succeeded', 'failed')
	`,
		catalog.JobFailed,
		input.FailureMessage,
		formatTimestamp(input.FailedAt),
		formatTimestamp(input.FailedAt),
		input.ID,
	)
	if err != nil {
		return catalog.Job{}, fmt.Errorf("fail job: %w", err)
	}
	if err := requireAffected(result, "job"); err != nil {
		existing, getErr := store.GetJob(ctx, input.ID)
		if getErr != nil {
			return catalog.Job{}, err
		}
		if jobTerminal(existing.State) {
			return catalog.Job{}, fmt.Errorf("%w: job %q is already terminal", catalog.ErrConflict, input.ID)
		}

		return catalog.Job{}, err
	}

	return store.GetJob(ctx, input.ID)
}

// ListIncompleteJobs returns unfinished jobs in creation order.
func (store *Store) ListIncompleteJobs(ctx context.Context) ([]catalog.Job, error) {
	rows, err := store.db.QueryContext(ctx, `
		SELECT `+jobColumns+`
		FROM jobs
		WHERE state IN ('queued', 'running')
		ORDER BY created_at, id
	`)
	if err != nil {
		return nil, fmt.Errorf("list incomplete jobs: %w", err)
	}
	defer rows.Close()

	var jobs []catalog.Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list incomplete jobs: %w", err)
	}

	return jobs, nil
}

// ListIncompletePublicationJobs returns unfinished publication jobs in creation order.
func (store *Store) ListIncompletePublicationJobs(ctx context.Context) ([]catalog.PublicationJob, error) {
	rows, err := store.db.QueryContext(ctx, `
		SELECT `+publicationJobColumns+`
		FROM publication_jobs
		JOIN jobs ON jobs.id = publication_jobs.job_id
		WHERE jobs.state IN ('queued', 'running')
		ORDER BY jobs.created_at, jobs.id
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
		uploads, err := listPublicationJobUploads(ctx, store.db, jobs[index].ID)
		if err != nil {
			return nil, err
		}
		jobs[index].Uploads = uploads
	}

	return jobs, nil
}

func insertJob(ctx context.Context, q execer, job catalog.Job) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO jobs (
			id, kind, state, phase, progress_percent, active_key, staging_path,
			created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		job.ID,
		job.Kind,
		job.State,
		job.Phase,
		job.ProgressPercent,
		job.ActiveKey,
		job.StagingPath,
		formatTimestamp(job.CreatedAt),
		formatTimestamp(job.UpdatedAt),
	)
	if err != nil {
		return fmt.Errorf("%w: create job: %w", catalog.ErrConflict, err)
	}

	return nil
}

func insertPublicationJobDetail(ctx context.Context, q execer, input catalog.CreatePublicationJobInput) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO publication_jobs (
			job_id, release_name, version, os, architecture, variant, format, publish_metadata_json
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`,
		input.ID,
		input.Identity.ReleaseName,
		input.Identity.Version,
		input.Identity.OS,
		input.Identity.Architecture,
		input.Identity.Variant,
		input.Format,
		input.PublishMetadataJSON,
	)
	if err != nil {
		return fmt.Errorf("%w: create publication job: %w", catalog.ErrConflict, err)
	}

	return nil
}

func insertPublicationJobUploadRow(
	ctx context.Context,
	q execer,
	jobID catalog.JobID,
	upload catalog.PublicationJobUpload,
) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO publication_job_uploads (
			job_id, format, source_filename, staging_path, source_sha256, size_bytes
		)
		VALUES (?, ?, ?, ?, ?, ?)
	`,
		jobID,
		upload.Format,
		upload.SourceFilename,
		upload.StagingPath,
		upload.SourceSHA256.String(),
		upload.SizeBytes,
	)
	if err != nil {
		return fmt.Errorf("%w: record publication job upload: %w", catalog.ErrConflict, err)
	}

	return nil
}

func getJob(ctx context.Context, q queryer, id catalog.JobID) (catalog.Job, error) {
	row := q.QueryRowContext(ctx, `
		SELECT `+jobColumns+`
		FROM jobs
		WHERE id = ?
	`, id)

	job, err := scanJob(row)
	if err != nil {
		return catalog.Job{}, mapNotFound(err, "job")
	}

	return job, nil
}

func getPublicationJob(ctx context.Context, q queryer, id catalog.JobID) (catalog.PublicationJob, error) {
	row := q.QueryRowContext(ctx, `
		SELECT `+publicationJobColumns+`
		FROM publication_jobs
		JOIN jobs ON jobs.id = publication_jobs.job_id
		WHERE publication_jobs.job_id = ?
	`, id)

	job, err := scanPublicationJob(row)
	if err != nil {
		return catalog.PublicationJob{}, mapNotFound(err, "publication job")
	}

	uploads, err := listPublicationJobUploads(ctx, q, id)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	job.Uploads = uploads

	return job, nil
}

func jobTerminal(state catalog.JobState) bool {
	return state == catalog.JobSucceeded || state == catalog.JobFailed
}

func requireUploadRecorded(ctx context.Context, store *Store, result sql.Result, jobID catalog.JobID) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read affected rows: %w", err)
	}
	if affected > 0 {
		return nil
	}

	existing, err := store.GetJob(ctx, jobID)
	if err != nil {
		return err
	}
	if jobTerminal(existing.State) {
		return fmt.Errorf("%w: job %q is already terminal", catalog.ErrConflict, jobID)
	}

	return fmt.Errorf("%w: publication job", catalog.ErrNotFound)
}

func scanJob(scanner rowScanner) (catalog.Job, error) {
	var job catalog.Job
	var failureMessage sql.NullString
	var createdAt string
	var updatedAt string
	var startedAt sql.NullString
	var finishedAt sql.NullString

	err := scanner.Scan(
		&job.ID,
		&job.Kind,
		&job.State,
		&job.Phase,
		&job.ProgressPercent,
		&job.ActiveKey,
		&job.StagingPath,
		&failureMessage,
		&createdAt,
		&updatedAt,
		&startedAt,
		&finishedAt,
	)
	if err != nil {
		return catalog.Job{}, err
	}

	job.FailureMessage = emptyWhenNull(failureMessage)
	parsedCreatedAt, err := parseTimestamp(createdAt)
	if err != nil {
		return catalog.Job{}, err
	}
	job.CreatedAt = parsedCreatedAt
	parsedUpdatedAt, err := parseTimestamp(updatedAt)
	if err != nil {
		return catalog.Job{}, err
	}
	job.UpdatedAt = parsedUpdatedAt
	parsedStartedAt, ok, err := parseOptionalTimestamp(startedAt)
	if err != nil {
		return catalog.Job{}, err
	}
	if ok {
		job.StartedAt = &parsedStartedAt
	}
	parsedFinishedAt, ok, err := parseOptionalTimestamp(finishedAt)
	if err != nil {
		return catalog.Job{}, err
	}
	if ok {
		job.FinishedAt = &parsedFinishedAt
	}

	return job, nil
}

func scanPublicationJob(scanner rowScanner) (catalog.PublicationJob, error) {
	var publicationJob catalog.PublicationJob
	var variantID sql.NullString
	var formatID sql.NullString

	job, err := scanJob(publicationJobScanner{
		scanner: scanner,
		dest: []any{
			&publicationJob.Identity.ReleaseName,
			&publicationJob.Identity.Version,
			&publicationJob.Identity.OS,
			&publicationJob.Identity.Architecture,
			&publicationJob.Identity.Variant,
			&publicationJob.Format,
			&publicationJob.PublishMetadataJSON,
			&variantID,
			&formatID,
		},
	})
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	publicationJob.Job = job
	publicationJob.ImageVariantID = catalog.ImageVariantID(emptyWhenNull(variantID))
	publicationJob.ImageFormatID = catalog.ImageVariantFormatID(emptyWhenNull(formatID))

	return publicationJob, nil
}

type publicationJobScanner struct {
	scanner rowScanner
	dest    []any
}

func (scanner publicationJobScanner) Scan(dest ...any) error {
	allDest := make([]any, 0, len(dest)+len(scanner.dest))
	allDest = append(allDest, dest...)
	allDest = append(allDest, scanner.dest...)

	return scanner.scanner.Scan(allDest...)
}

func listPublicationJobUploads(
	ctx context.Context,
	q queryer,
	id catalog.JobID,
) ([]catalog.PublicationJobUpload, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT format, source_filename, staging_path, source_sha256, size_bytes
		FROM publication_job_uploads
		WHERE job_id = ?
		ORDER BY format
	`, id)
	if err != nil {
		return nil, fmt.Errorf("list publication job uploads: %w", err)
	}
	defer rows.Close()

	var uploads []catalog.PublicationJobUpload
	for rows.Next() {
		var upload catalog.PublicationJobUpload
		var sourceSHA256 string
		if err := rows.Scan(
			&upload.Format,
			&upload.SourceFilename,
			&upload.StagingPath,
			&sourceSHA256,
			&upload.SizeBytes,
		); err != nil {
			return nil, fmt.Errorf("scan publication job upload: %w", err)
		}
		digest, err := cas.ParseSHA256Digest(sourceSHA256)
		if err != nil {
			return nil, fmt.Errorf("parse publication job upload source digest: %w", err)
		}
		upload.SourceSHA256 = digest
		uploads = append(uploads, upload)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list publication job uploads: %w", err)
	}

	return uploads, nil
}

func activePublicationExistsOnConflict(ctx context.Context, q queryer, activeKey string) bool {
	var count int
	err := q.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM jobs
		WHERE kind = ?
			AND active_key = ?
			AND state IN ('queued', 'running')
	`, catalog.JobKindPublication, activeKey).Scan(&count)

	return err == nil && count > 0
}

func activePublicationError(identity catalog.VariantIdentity, format catalog.ImageFormat) error {
	return fmt.Errorf("%w: %s", catalog.ErrActivePublication, catalog.PublicationActiveKey(identity, format))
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

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func updatePublicationJobResult(
	ctx context.Context,
	q execer,
	jobID catalog.JobID,
	variantID catalog.ImageVariantID,
	formatID catalog.ImageVariantFormatID,
) error {
	result, err := q.ExecContext(ctx, `
		UPDATE publication_jobs
		SET
			image_variant_id = ?,
			image_format_id = ?
		WHERE job_id = ?
			AND (image_variant_id IS NULL OR image_variant_id = ?)
			AND (image_format_id IS NULL OR image_format_id = ?)
	`,
		variantID,
		formatID,
		jobID,
		variantID,
		formatID,
	)
	if err != nil {
		return fmt.Errorf("update publication job result: %w", err)
	}

	return requireAffected(result, "publication job")
}
