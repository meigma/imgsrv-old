package rqlite

import (
	"context"
	"errors"
	"fmt"

	"github.com/meigma/imgsrv/internal/cas"
	"github.com/meigma/imgsrv/internal/catalog"
)

const publicationJobColumns = `
	id, state, progress_percent, release_name, version, os, architecture, variant, staging_path,
	publish_metadata_json, image_variant_id, failure_message, created_at, updated_at,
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
	publication_jobs.staging_path AS staging_path,
	publication_jobs.publish_metadata_json AS publish_metadata_json,
	publication_jobs.image_variant_id AS image_variant_id,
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

	active, err := store.activePublicationExists(ctx, input.Identity)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	if active {
		return catalog.PublicationJob{}, fmt.Errorf("%w: %s/%s/%s/%s/%s",
			catalog.ErrActivePublication,
			input.Identity.ReleaseName,
			input.Identity.Version,
			input.Identity.OS,
			input.Identity.Architecture,
			input.Identity.Variant,
		)
	}

	_, err = store.client.execute(ctx, false, []statement{sqlStatement(`
		INSERT INTO publication_jobs (
			id, state, progress_percent, release_name, version, os, architecture, variant, staging_path,
			publish_metadata_json, created_at, updated_at
		)
		VALUES (?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		input.ID,
		catalog.JobReceived,
		input.Identity.ReleaseName,
		input.Identity.Version,
		input.Identity.OS,
		input.Identity.Architecture,
		input.Identity.Variant,
		input.StagingPath,
		input.PublishMetadataJSON,
		formatTimestamp(input.CreatedAt),
		formatTimestamp(input.CreatedAt),
	)})
	if err != nil {
		if activeErr, activeCheckErr := store.activePublicationExists(
			ctx,
			input.Identity,
		); activeCheckErr == nil &&
			activeErr {
			return catalog.PublicationJob{}, fmt.Errorf("%w: %s/%s/%s/%s/%s",
				catalog.ErrActivePublication,
				input.Identity.ReleaseName,
				input.Identity.Version,
				input.Identity.OS,
				input.Identity.Architecture,
				input.Identity.Variant,
			)
		}

		return catalog.PublicationJob{}, mapRqliteConflict(err, "create publication job")
	}

	return store.GetPublicationJob(ctx, input.ID)
}

// RecordJobArtifact records a staged artifact for a publication job.
func (store *Store) RecordJobArtifact(
	ctx context.Context,
	input catalog.RecordJobArtifactInput,
) (catalog.JobArtifact, error) {
	if err := input.Validate(); err != nil {
		return catalog.JobArtifact{}, err
	}

	results, err := store.client.execute(ctx, false, []statement{sqlStatement(`
		INSERT INTO publication_job_artifacts (
			job_id, artifact_type, source_filename, staging_path, source_sha256, size_bytes
		)
		SELECT id, ?, ?, ?, ?, ?
		FROM publication_jobs
		WHERE id = ?
			AND state NOT IN ('published', 'failed')
	`,
		input.Artifact.Type,
		input.Artifact.SourceFilename,
		input.Artifact.StagingPath,
		input.Artifact.SourceSHA256.String(),
		input.Artifact.SizeBytes,
		input.JobID,
	)})
	if err != nil {
		return catalog.JobArtifact{}, mapRqliteConflict(err, "record job artifact")
	}
	if err := store.requireArtifactRecorded(ctx, results[0], input.JobID); err != nil {
		return catalog.JobArtifact{}, err
	}

	return input.Artifact, nil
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
		SELECT
			`+publicationJobSelectColumns+`,
			publication_job_artifacts.artifact_type AS artifact_type,
			publication_job_artifacts.source_filename AS source_filename,
			publication_job_artifacts.staging_path AS artifact_staging_path,
			publication_job_artifacts.source_sha256 AS source_sha256,
			publication_job_artifacts.size_bytes AS size_bytes
		FROM publication_jobs
		LEFT JOIN publication_job_artifacts
			ON publication_job_artifacts.job_id = publication_jobs.id
		WHERE publication_jobs.state IN ('received', 'validating', 'packaging', 'publishing')
		ORDER BY
			publication_jobs.created_at,
			publication_jobs.id,
			publication_job_artifacts.artifact_type
	`)
	if err != nil {
		return nil, fmt.Errorf("list incomplete publication jobs: %w", err)
	}

	jobsByID := make(map[catalog.JobID]int)
	jobs := make([]catalog.PublicationJob, 0, len(rows))
	for _, row := range rows {
		jobID, err := jobIDValue(row, "id")
		if err != nil {
			return nil, err
		}
		index, ok := jobsByID[jobID]
		if !ok {
			job, err := scanPublicationJob(row)
			if err != nil {
				return nil, err
			}
			jobsByID[jobID] = len(jobs)
			jobs = append(jobs, job)
			index = len(jobs) - 1
		}
		if row["artifact_type"] != nil {
			artifactRow := map[string]any{
				"artifact_type":   row["artifact_type"],
				"source_filename": row["source_filename"],
				"staging_path":    row["artifact_staging_path"],
				"source_sha256":   row["source_sha256"],
				"size_bytes":      row["size_bytes"],
			}
			artifact, err := scanJobArtifact(artifactRow)
			if err != nil {
				return nil, err
			}
			jobs[index].Artifacts = append(jobs[index].Artifacts, artifact)
		}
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
	artifacts, err := store.listJobArtifacts(ctx, id)
	if err != nil {
		return catalog.PublicationJob{}, err
	}
	job.Artifacts = artifacts

	return job, nil
}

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

func (store *Store) listJobArtifacts(ctx context.Context, id catalog.JobID) ([]catalog.JobArtifact, error) {
	rows, err := store.client.query(ctx, `
		SELECT artifact_type, source_filename, staging_path, source_sha256, size_bytes
		FROM publication_job_artifacts
		WHERE job_id = ?
		ORDER BY artifact_type
	`, id)
	if err != nil {
		return nil, fmt.Errorf("list job artifacts: %w", err)
	}

	artifacts := make([]catalog.JobArtifact, 0, len(rows))
	for _, row := range rows {
		artifact, err := scanJobArtifact(row)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}

	return artifacts, nil
}

func scanJobArtifact(row map[string]any) (catalog.JobArtifact, error) {
	var artifact catalog.JobArtifact
	var err error

	artifactType, err := stringValue(row, "artifact_type")
	if err != nil {
		return catalog.JobArtifact{}, err
	}
	artifact.Type = catalog.ArtifactType(artifactType)
	if artifact.SourceFilename, err = stringValue(row, "source_filename"); err != nil {
		return catalog.JobArtifact{}, err
	}
	if artifact.StagingPath, err = stringValue(row, "staging_path"); err != nil {
		return catalog.JobArtifact{}, err
	}
	sourceSHA256, err := stringValue(row, "source_sha256")
	if err != nil {
		return catalog.JobArtifact{}, err
	}
	artifact.SourceSHA256, err = cas.ParseSHA256Digest(sourceSHA256)
	if err != nil {
		return catalog.JobArtifact{}, fmt.Errorf("parse job artifact source digest: %w", err)
	}
	if artifact.SizeBytes, err = int64Value(row, "size_bytes"); err != nil {
		return catalog.JobArtifact{}, err
	}

	return artifact, nil
}

func (store *Store) activePublicationExists(ctx context.Context, identity catalog.VariantIdentity) (bool, error) {
	rows, err := store.client.query(ctx, `
		SELECT COUNT(*) AS count
		FROM publication_jobs
		WHERE
			release_name = ?
			AND version = ?
			AND os = ?
			AND architecture = ?
			AND variant = ?
			AND state IN ('received', 'validating', 'packaging', 'publishing')
	`,
		identity.ReleaseName,
		identity.Version,
		identity.OS,
		identity.Architecture,
		identity.Variant,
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

func (store *Store) requireArtifactRecorded(ctx context.Context, result result, jobID catalog.JobID) error {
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
