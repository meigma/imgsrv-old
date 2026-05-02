package rqlite

import (
	"context"
	"errors"
	"fmt"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const jobColumns = `
	id, kind, state, phase, progress_percent, active_key,
	failure_message, created_at, updated_at, started_at, finished_at
`

const jobSelectColumns = `
	jobs.id AS id,
	jobs.kind AS kind,
	jobs.state AS state,
	jobs.phase AS phase,
	jobs.progress_percent AS progress_percent,
	jobs.active_key AS active_key,
	jobs.failure_message AS failure_message,
	jobs.created_at AS created_at,
	jobs.updated_at AS updated_at,
	jobs.started_at AS started_at,
	jobs.finished_at AS finished_at
`

const publicationJobSelectColumns = jobSelectColumns + `,
	publication_jobs.release_name AS release_name,
	publication_jobs.version AS version,
	publication_jobs.os AS os,
	publication_jobs.architecture AS architecture,
	publication_jobs.variant AS variant,
	publication_jobs.format AS format,
	publication_jobs.publish_metadata_json AS publish_metadata_json,
	publication_jobs.image_variant_id AS image_variant_id,
	publication_jobs.image_format_id AS image_format_id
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
	active, err := store.activePublicationExists(ctx, activeKey)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if active {
		return catalog.PublicationJob{}, activePublicationError(input.Identity, input.Format)
	}

	_, err = store.client.execute(ctx, true, []statement{
		insertJobStatement(catalog.Job{
			ID:              input.ID,
			Kind:            catalog.JobKindPublication,
			State:           catalog.JobQueued,
			Phase:           catalog.JobPhaseReceived,
			ProgressPercent: 0,
			ActiveKey:       activeKey,
			CreatedAt:       input.CreatedAt,
			UpdatedAt:       input.CreatedAt,
		}),
		insertPublicationJobStatement(input),
	})
	if err != nil {
		activeErr, activeCheckErr := store.activePublicationExists(ctx, activeKey)
		if activeCheckErr == nil && activeErr {
			return catalog.PublicationJob{}, activePublicationError(input.Identity, input.Format)
		}

		return catalog.PublicationJob{}, mapRqliteConflict(err, "create publication job")
	}

	return store.GetPublicationJob(ctx, input.ID)
}

// CreatePublicationJobWithSource creates a queued publication job and records its accepted source artifact atomically.
func (store *Store) CreatePublicationJobWithSource(
	ctx context.Context,
	input catalog.CreatePublicationJobWithSourceInput,
) (catalog.PublicationJob, error) {
	if err := input.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	activeKey := input.Job.ActiveKey()
	active, err := store.activePublicationExists(ctx, activeKey)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if active {
		return catalog.PublicationJob{}, activePublicationError(input.Job.Identity, input.Job.Format)
	}

	_, err = store.client.execute(ctx, true, []statement{
		insertJobStatement(catalog.Job{
			ID:              input.Job.ID,
			Kind:            catalog.JobKindPublication,
			State:           catalog.JobQueued,
			Phase:           catalog.JobPhaseReceived,
			ProgressPercent: 0,
			ActiveKey:       activeKey,
			CreatedAt:       input.Job.CreatedAt,
			UpdatedAt:       input.Job.CreatedAt,
		}),
		insertPublicationJobStatement(input.Job),
		insertPublicationSourceArtifactStatement(input.Job.ID, input.Source),
	})
	if err != nil {
		activeErr, activeCheckErr := store.activePublicationExists(ctx, activeKey)
		if activeCheckErr == nil && activeErr {
			return catalog.PublicationJob{}, activePublicationError(input.Job.Identity, input.Job.Format)
		}

		return catalog.PublicationJob{}, mapRqliteConflict(err, "create publication job with source")
	}

	return store.GetPublicationJob(ctx, input.Job.ID)
}

// RecordPublicationSourceArtifact records an accepted source artifact for a publication job.
func (store *Store) RecordPublicationSourceArtifact(
	ctx context.Context,
	input catalog.RecordPublicationSourceArtifactInput,
) (catalog.AcceptedSourceArtifact, error) {
	if err := input.Validate(); err != nil {
		return catalog.AcceptedSourceArtifact{}, err
	}

	results, err := store.client.execute(ctx, false, []statement{sqlStatement(`
			INSERT INTO publication_source_artifacts (
				job_id, format, source_filename, source_location_kind, source_location_value, source_sha256, size_bytes
			)
			SELECT publication_jobs.job_id, ?, ?, ?, ?, ?, ?
			FROM publication_jobs
			JOIN jobs ON jobs.id = publication_jobs.job_id
			WHERE publication_jobs.job_id = ?
			AND publication_jobs.format = ?
			AND jobs.state NOT IN ('succeeded', 'failed')
		`,
		input.Source.Format,
		input.Source.SourceFilename,
		input.Source.Location.Kind,
		input.Source.Location.Value,
		input.Source.SourceSHA256.String(),
		input.Source.SizeBytes,
		input.JobID,
		input.Source.Format,
	)})
	if err != nil {
		return catalog.AcceptedSourceArtifact{}, mapRqliteConflict(err, "record publication source artifact")
	}
	if err := store.requireSourceArtifactRecorded(ctx, results[0], input.JobID); err != nil {
		return catalog.AcceptedSourceArtifact{}, err
	}

	return input.Source, nil
}

// GetJob returns a generic job by ID.
func (store *Store) GetJob(ctx context.Context, id catalog.JobID) (catalog.Job, error) {
	if err := id.Validate(); err != nil {
		return catalog.Job{}, err
	}

	return store.getJob(ctx, id)
}

// GetPublicationJob returns a publication job by ID.
func (store *Store) GetPublicationJob(ctx context.Context, id catalog.JobID) (catalog.PublicationJob, error) {
	if err := id.Validate(); err != nil {
		return catalog.PublicationJob{}, err
	}

	return store.getPublicationJob(ctx, id)
}

// SetJobState updates the durable state and progress for a job.
func (store *Store) SetJobState(
	ctx context.Context,
	input catalog.SetJobStateInput,
) (catalog.Job, error) {
	if err := input.Validate(); err != nil {
		return catalog.Job{}, err
	}

	results, err := store.client.execute(ctx, false, []statement{sqlStatement(`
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
	)})
	if err != nil {
		return catalog.Job{}, fmt.Errorf("update job state: %w", err)
	}
	if err := store.requireAffected(ctx, results[0], input.ID, "job"); err != nil {
		return catalog.Job{}, err
	}

	return store.GetJob(ctx, input.ID)
}

// FailJob marks a job failed with a caller-facing failure message.
func (store *Store) FailJob(ctx context.Context, input catalog.FailJobInput) (catalog.Job, error) {
	if err := input.Validate(); err != nil {
		return catalog.Job{}, err
	}

	results, err := store.client.execute(ctx, false, []statement{sqlStatement(`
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
	)})
	if err != nil {
		return catalog.Job{}, fmt.Errorf("fail job: %w", err)
	}
	if err := store.requireAffected(ctx, results[0], input.ID, "job"); err != nil {
		return catalog.Job{}, err
	}

	return store.GetJob(ctx, input.ID)
}

// ListIncompleteJobs returns unfinished jobs in creation order.
func (store *Store) ListIncompleteJobs(ctx context.Context) ([]catalog.Job, error) {
	rows, err := store.client.queryWeak(ctx, `
		SELECT `+jobSelectColumns+`
		FROM jobs
		WHERE jobs.state IN ('queued', 'running')
		ORDER BY jobs.created_at, jobs.id
	`)
	if err != nil {
		return nil, fmt.Errorf("list incomplete jobs: %w", err)
	}

	jobs := make([]catalog.Job, 0, len(rows))
	for _, row := range rows {
		job, err := scanJob(row)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}

	return jobs, nil
}

// ListIncompletePublicationJobs returns unfinished publication jobs in creation order.
func (store *Store) ListIncompletePublicationJobs(ctx context.Context) ([]catalog.PublicationJob, error) {
	rows, err := store.client.queryWeak(ctx, `
		SELECT `+publicationJobSelectColumns+`
		FROM publication_jobs
		JOIN jobs ON jobs.id = publication_jobs.job_id
		WHERE jobs.state IN ('queued', 'running')
		ORDER BY jobs.created_at, jobs.id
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
		sources, err := store.listPublicationSourceArtifacts(ctx, job.ID)
		if err != nil {
			return nil, err
		}
		job.Sources = sources
		jobs = append(jobs, job)
	}

	return jobs, nil
}

func insertJobStatement(job catalog.Job) statement {
	return sqlStatement(`
			INSERT INTO jobs (
				id, kind, state, phase, progress_percent, active_key,
				created_at, updated_at
			)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`,
		job.ID,
		job.Kind,
		job.State,
		job.Phase,
		job.ProgressPercent,
		job.ActiveKey,
		formatTimestamp(job.CreatedAt),
		formatTimestamp(job.UpdatedAt),
	)
}

func insertPublicationJobStatement(input catalog.CreatePublicationJobInput) statement {
	return sqlStatement(`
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
}

func insertPublicationSourceArtifactStatement(jobID catalog.JobID, source catalog.AcceptedSourceArtifact) statement {
	return sqlStatement(`
			INSERT INTO publication_source_artifacts (
				job_id, format, source_filename, source_location_kind, source_location_value, source_sha256, size_bytes
			)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`,
		jobID,
		source.Format,
		source.SourceFilename,
		source.Location.Kind,
		source.Location.Value,
		source.SourceSHA256.String(),
		source.SizeBytes,
	)
}

func (store *Store) getJob(ctx context.Context, id catalog.JobID) (catalog.Job, error) {
	rows, err := store.client.query(ctx, `
		SELECT `+jobColumns+`
		FROM jobs
		WHERE id = ?
	`, id)
	if err != nil {
		return catalog.Job{}, fmt.Errorf("get job: %w", err)
	}
	if len(rows) == 0 {
		return catalog.Job{}, fmt.Errorf("%w: job", catalog.ErrNotFound)
	}

	return scanJob(rows[0])
}

func (store *Store) getPublicationJob(ctx context.Context, id catalog.JobID) (catalog.PublicationJob, error) {
	rows, err := store.client.query(ctx, `
		SELECT `+publicationJobSelectColumns+`
		FROM publication_jobs
		JOIN jobs ON jobs.id = publication_jobs.job_id
		WHERE publication_jobs.job_id = ?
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
	sources, err := store.listPublicationSourceArtifacts(ctx, id)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	job.Sources = sources

	return job, nil
}

func scanJob(row map[string]any) (catalog.Job, error) {
	var job catalog.Job
	var err error

	if job.ID, err = jobIDValue(row, "id"); err != nil {
		return catalog.Job{}, err
	}
	kind, err := stringValue(row, "kind")
	if err != nil {
		return catalog.Job{}, err
	}
	job.Kind = catalog.JobKind(kind)
	state, err := stringValue(row, "state")
	if err != nil {
		return catalog.Job{}, err
	}
	job.State = catalog.JobState(state)
	phase, err := stringValue(row, "phase")
	if err != nil {
		return catalog.Job{}, err
	}
	job.Phase = catalog.JobPhase(phase)
	if job.ProgressPercent, err = intValue(row, "progress_percent"); err != nil {
		return catalog.Job{}, err
	}
	if job.ActiveKey, err = stringValue(row, "active_key"); err != nil {
		return catalog.Job{}, err
	}
	if job.FailureMessage, err = optionalStringValue(row, "failure_message"); err != nil {
		return catalog.Job{}, err
	}
	createdAt, err := stringValue(row, "created_at")
	if err != nil {
		return catalog.Job{}, err
	}
	if job.CreatedAt, err = parseTimestamp(createdAt); err != nil {
		return catalog.Job{}, err
	}
	updatedAt, err := stringValue(row, "updated_at")
	if err != nil {
		return catalog.Job{}, err
	}
	if job.UpdatedAt, err = parseTimestamp(updatedAt); err != nil {
		return catalog.Job{}, err
	}
	if job.StartedAt, err = optionalTimestampValue(row, "started_at"); err != nil {
		return catalog.Job{}, err
	}
	if job.FinishedAt, err = optionalTimestampValue(row, "finished_at"); err != nil {
		return catalog.Job{}, err
	}

	return job, nil
}

func scanPublicationJob(row map[string]any) (catalog.PublicationJob, error) {
	var publicationJob catalog.PublicationJob
	var err error

	if publicationJob.Job, err = scanJob(row); err != nil {
		return catalog.PublicationJob{}, err
	}
	if publicationJob.Identity.ReleaseName, err = stringValue(row, "release_name"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if publicationJob.Identity.Version, err = stringValue(row, "version"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if publicationJob.Identity.OS, err = stringValue(row, "os"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if publicationJob.Identity.Architecture, err = stringValue(row, "architecture"); err != nil {
		return catalog.PublicationJob{}, err
	}
	if publicationJob.Identity.Variant, err = stringValue(row, "variant"); err != nil {
		return catalog.PublicationJob{}, err
	}
	format, err := stringValue(row, "format")
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	publicationJob.Format = catalog.ImageFormat(format)
	if publicationJob.PublishMetadataJSON, err = stringValue(row, "publish_metadata_json"); err != nil {
		return catalog.PublicationJob{}, err
	}
	imageID, err := optionalStringValue(row, "image_variant_id")
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	publicationJob.ImageVariantID = catalog.ImageVariantID(imageID)
	formatID, err := optionalStringValue(row, "image_format_id")
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	publicationJob.ImageFormatID = catalog.ImageVariantFormatID(formatID)

	return publicationJob, nil
}

func (store *Store) listPublicationSourceArtifacts(
	ctx context.Context,
	id catalog.JobID,
) ([]catalog.AcceptedSourceArtifact, error) {
	rows, err := store.client.query(ctx, `
			SELECT format, source_filename, source_location_kind, source_location_value, source_sha256, size_bytes
			FROM publication_source_artifacts
			WHERE job_id = ?
			ORDER BY format
	`, id)
	if err != nil {
		return nil, fmt.Errorf("list publication source artifacts: %w", err)
	}

	sources := make([]catalog.AcceptedSourceArtifact, 0, len(rows))
	for _, row := range rows {
		source, err := scanPublicationSourceArtifact(row)
		if err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}

	return sources, nil
}

func scanPublicationSourceArtifact(row map[string]any) (catalog.AcceptedSourceArtifact, error) {
	var source catalog.AcceptedSourceArtifact
	var err error

	format, err := stringValue(row, "format")
	if err != nil {
		return catalog.AcceptedSourceArtifact{}, err
	}
	source.Format = catalog.ImageFormat(format)
	if source.SourceFilename, err = stringValue(row, "source_filename"); err != nil {
		return catalog.AcceptedSourceArtifact{}, err
	}
	locationKind, err := stringValue(row, "source_location_kind")
	if err != nil {
		return catalog.AcceptedSourceArtifact{}, err
	}
	source.Location.Kind = catalog.SourceLocationKind(locationKind)
	if source.Location.Value, err = stringValue(row, "source_location_value"); err != nil {
		return catalog.AcceptedSourceArtifact{}, err
	}
	sourceSHA256, err := stringValue(row, "source_sha256")
	if err != nil {
		return catalog.AcceptedSourceArtifact{}, err
	}
	source.SourceSHA256, err = cas.ParseSHA256Digest(sourceSHA256)
	if err != nil {
		return catalog.AcceptedSourceArtifact{}, fmt.Errorf("parse publication source artifact digest: %w", err)
	}
	if source.SizeBytes, err = int64Value(row, "size_bytes"); err != nil {
		return catalog.AcceptedSourceArtifact{}, err
	}

	return source, nil
}

func (store *Store) activePublicationExists(ctx context.Context, activeKey string) (bool, error) {
	rows, err := store.client.query(ctx, `
		SELECT COUNT(*) AS count
		FROM jobs
		WHERE kind = ?
			AND active_key = ?
			AND state IN ('queued', 'running')
	`, catalog.JobKindPublication, activeKey)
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
	return fmt.Errorf("%w: %s", catalog.ErrActivePublication, catalog.PublicationActiveKey(identity, format))
}

func (store *Store) requireSourceArtifactRecorded(ctx context.Context, result result, jobID catalog.JobID) error {
	affected, err := resultRowsAffected(result)
	if err != nil {
		return err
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

func (store *Store) requireAffected(ctx context.Context, result result, id catalog.JobID, resource string) error {
	affected, err := resultRowsAffected(result)
	if err != nil {
		return err
	}
	if affected > 0 {
		return nil
	}

	existing, getErr := store.GetJob(ctx, id)
	if getErr != nil {
		if errors.Is(getErr, catalog.ErrNotFound) {
			return fmt.Errorf("%w: %s", catalog.ErrNotFound, resource)
		}
		return getErr
	}
	if jobTerminal(existing.State) {
		return fmt.Errorf("%w: job %q is already terminal", catalog.ErrConflict, id)
	}

	return fmt.Errorf("%w: %s", catalog.ErrNotFound, resource)
}

func jobTerminal(state catalog.JobState) bool {
	return state == catalog.JobSucceeded || state == catalog.JobFailed
}

func jobIDValue(row map[string]any, column string) (catalog.JobID, error) {
	value, err := stringValue(row, column)
	if err != nil {
		return "", err
	}

	return catalog.JobID(value), nil
}

func updatePublicationJobResultStatement(
	jobID catalog.JobID,
	variantID catalog.ImageVariantID,
	formatID catalog.ImageVariantFormatID,
) statement {
	return sqlStatement(`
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
}
