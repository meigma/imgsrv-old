-- +goose Up
-- +goose StatementBegin
CREATE TRIGGER releases_guard_update
BEFORE UPDATE ON releases
BEGIN
    SELECT CASE
        WHEN OLD.id IS NOT NEW.id
            OR OLD.name IS NOT NEW.name
            OR OLD.created_at IS NOT NEW.created_at
        THEN RAISE(ABORT, 'releases immutable fields cannot change')
    END;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER releases_no_delete
BEFORE DELETE ON releases
BEGIN
    SELECT RAISE(ABORT, 'releases cannot be deleted');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER release_versions_guard_update
BEFORE UPDATE ON release_versions
BEGIN
    SELECT CASE
        WHEN OLD.tombstoned_at IS NOT NULL
        THEN RAISE(ABORT, 'tombstoned release_versions cannot change')
    END;

    SELECT CASE
        WHEN OLD.id IS NOT NEW.id
            OR OLD.release_id IS NOT NEW.release_id
            OR OLD.version IS NOT NEW.version
            OR OLD.published_at IS NOT NEW.published_at
            OR OLD.created_at IS NOT NEW.created_at
            OR OLD.updated_at IS NOT NEW.updated_at
        THEN RAISE(ABORT, 'release_versions immutable fields cannot change')
    END;

    SELECT CASE
        WHEN NOT (
            OLD.tombstoned_at IS NULL
            AND OLD.tombstone_reason IS NULL
            AND NEW.tombstoned_at IS NOT NULL
            AND NEW.tombstone_reason IS NOT NULL
        )
        THEN RAISE(ABORT, 'invalid release_versions tombstone update')
    END;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER release_versions_no_delete
BEFORE DELETE ON release_versions
BEGIN
    SELECT RAISE(ABORT, 'release_versions are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER image_variants_guard_update
BEFORE UPDATE ON image_variants
BEGIN
    SELECT CASE
        WHEN OLD.tombstoned_at IS NOT NULL
        THEN RAISE(ABORT, 'tombstoned image_variants cannot change')
    END;

    SELECT CASE
        WHEN OLD.id IS NOT NEW.id
            OR OLD.release_version_id IS NOT NEW.release_version_id
            OR OLD.os IS NOT NEW.os
            OR OLD.os_release IS NOT NEW.os_release
            OR OLD.architecture IS NOT NEW.architecture
            OR OLD.variant IS NOT NEW.variant
            OR OLD.description IS NOT NEW.description
            OR OLD.published_at IS NOT NEW.published_at
            OR OLD.created_at IS NOT NEW.created_at
            OR OLD.updated_at IS NOT NEW.updated_at
        THEN RAISE(ABORT, 'image_variants immutable fields cannot change')
    END;

    SELECT CASE
        WHEN NOT (
            OLD.tombstoned_at IS NULL
            AND OLD.tombstone_reason IS NULL
            AND NEW.tombstoned_at IS NOT NULL
            AND NEW.tombstone_reason IS NOT NULL
        )
        THEN RAISE(ABORT, 'invalid image_variants tombstone update')
    END;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER image_variants_no_delete
BEFORE DELETE ON image_variants
BEGIN
    SELECT RAISE(ABORT, 'image_variants are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER cas_blobs_no_update
BEFORE UPDATE ON cas_blobs
BEGIN
    SELECT RAISE(ABORT, 'cas_blobs are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER cas_blobs_no_delete
BEFORE DELETE ON cas_blobs
BEGIN
    SELECT RAISE(ABORT, 'cas_blobs are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER image_variant_formats_guard_update
BEFORE UPDATE ON image_variant_formats
BEGIN
    SELECT CASE
        WHEN OLD.tombstoned_at IS NOT NULL
        THEN RAISE(ABORT, 'tombstoned image_variant_formats cannot change')
    END;

    SELECT CASE
        WHEN OLD.id IS NOT NEW.id
            OR OLD.image_variant_id IS NOT NEW.image_variant_id
            OR OLD.format IS NOT NEW.format
            OR OLD.blob_algorithm IS NOT NEW.blob_algorithm
            OR OLD.blob_digest IS NOT NEW.blob_digest
            OR OLD.source_sha256 IS NOT NEW.source_sha256
            OR OLD.source_filename IS NOT NEW.source_filename
            OR OLD.published_at IS NOT NEW.published_at
            OR OLD.created_at IS NOT NEW.created_at
            OR OLD.updated_at IS NOT NEW.updated_at
        THEN RAISE(ABORT, 'image_variant_formats immutable fields cannot change')
    END;

    SELECT CASE
        WHEN NOT (
            OLD.tombstoned_at IS NULL
            AND OLD.tombstone_reason IS NULL
            AND NEW.tombstoned_at IS NOT NULL
            AND NEW.tombstone_reason IS NOT NULL
        )
        THEN RAISE(ABORT, 'invalid image_variant_formats tombstone update')
    END;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER image_variant_formats_no_delete
BEFORE DELETE ON image_variant_formats
BEGIN
    SELECT RAISE(ABORT, 'image_variant_formats are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER incus_image_materializations_qcow2_insert
BEFORE INSERT ON incus_image_materializations
WHEN NOT EXISTS (
    SELECT 1
    FROM image_variant_formats
    WHERE id = NEW.image_format_id
        AND format = 'qcow2'
)
BEGIN
    SELECT RAISE(ABORT, 'incus materializations require qcow2 image formats');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER incus_image_materializations_guard_update
BEFORE UPDATE ON incus_image_materializations
BEGIN
    SELECT CASE
        WHEN OLD.tombstoned_at IS NOT NULL
        THEN RAISE(ABORT, 'tombstoned incus_image_materializations cannot change')
    END;

    SELECT CASE
        WHEN OLD.id IS NOT NEW.id
            OR OLD.image_format_id IS NOT NEW.image_format_id
            OR OLD.metadata_blob_algorithm IS NOT NEW.metadata_blob_algorithm
            OR OLD.metadata_blob_digest IS NOT NEW.metadata_blob_digest
            OR OLD.metadata_source_sha256 IS NOT NEW.metadata_source_sha256
            OR OLD.simplestreams_architecture IS NOT NEW.simplestreams_architecture
            OR OLD.simplestreams_serial IS NOT NEW.simplestreams_serial
            OR OLD.simplestreams_product_key IS NOT NEW.simplestreams_product_key
            OR OLD.incus_fingerprint IS NOT NEW.incus_fingerprint
            OR OLD.published_at IS NOT NEW.published_at
            OR OLD.created_at IS NOT NEW.created_at
            OR OLD.updated_at IS NOT NEW.updated_at
        THEN RAISE(ABORT, 'incus_image_materializations immutable fields cannot change')
    END;

    SELECT CASE
        WHEN NOT (
            OLD.tombstoned_at IS NULL
            AND OLD.tombstone_reason IS NULL
            AND NEW.tombstoned_at IS NOT NULL
            AND NEW.tombstone_reason IS NOT NULL
        )
        THEN RAISE(ABORT, 'invalid incus_image_materializations tombstone update')
    END;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER incus_image_materializations_no_delete
BEFORE DELETE ON incus_image_materializations
BEGIN
    SELECT RAISE(ABORT, 'incus_image_materializations are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER jobs_no_terminal_update
BEFORE UPDATE ON jobs
WHEN OLD.state IN ('succeeded', 'failed')
BEGIN
    SELECT RAISE(ABORT, 'terminal jobs cannot change');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER publication_jobs_guard_update
BEFORE UPDATE ON publication_jobs
BEGIN
    SELECT CASE
        WHEN OLD.job_id IS NOT NEW.job_id
            OR OLD.release_name IS NOT NEW.release_name
            OR OLD.version IS NOT NEW.version
            OR OLD.os IS NOT NEW.os
            OR OLD.architecture IS NOT NEW.architecture
            OR OLD.variant IS NOT NEW.variant
            OR OLD.format IS NOT NEW.format
            OR OLD.publish_metadata_json IS NOT NEW.publish_metadata_json
        THEN RAISE(ABORT, 'publication_jobs immutable fields cannot change')
    END;

    SELECT CASE
        WHEN EXISTS (
                SELECT 1
                FROM jobs
                WHERE id = OLD.job_id
                    AND state IN ('succeeded', 'failed')
            )
        THEN RAISE(ABORT, 'terminal publication_jobs cannot change')
    END;

    SELECT CASE
        WHEN OLD.image_variant_id IS NOT NULL
            AND OLD.image_variant_id IS NOT NEW.image_variant_id
        THEN RAISE(ABORT, 'publication_jobs image result cannot change')
    END;

    SELECT CASE
        WHEN OLD.image_format_id IS NOT NULL
            AND OLD.image_format_id IS NOT NEW.image_format_id
        THEN RAISE(ABORT, 'publication_jobs format result cannot change')
    END;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER publication_jobs_no_delete
BEFORE DELETE ON publication_jobs
BEGIN
    SELECT RAISE(ABORT, 'publication_jobs are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER publication_source_artifacts_no_update
BEFORE UPDATE ON publication_source_artifacts
BEGIN
    SELECT RAISE(ABORT, 'publication_source_artifacts are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER publication_source_artifacts_no_delete
BEFORE DELETE ON publication_source_artifacts
BEGIN
    SELECT RAISE(ABORT, 'publication_source_artifacts are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER publication_source_artifacts_match_job_format_insert
BEFORE INSERT ON publication_source_artifacts
WHEN NOT EXISTS (
    SELECT 1
    FROM publication_jobs
    WHERE job_id = NEW.job_id
        AND format = NEW.format
)
BEGIN
    SELECT RAISE(ABORT, 'publication source artifacts must match publication job format');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER publication_source_artifacts_no_terminal_insert
BEFORE INSERT ON publication_source_artifacts
WHEN EXISTS (
    SELECT 1
    FROM jobs
    WHERE id = NEW.job_id
        AND state IN ('succeeded', 'failed')
)
BEGIN
    SELECT RAISE(ABORT, 'cannot add source artifacts to terminal publication jobs');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER alias_movements_no_update
BEFORE UPDATE ON alias_movements
BEGIN
    SELECT RAISE(ABORT, 'alias_movements are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER alias_movements_no_delete
BEFORE DELETE ON alias_movements
BEGIN
    SELECT RAISE(ABORT, 'alias_movements are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER aliases_guard_update
BEFORE UPDATE ON aliases
BEGIN
    SELECT CASE
        WHEN OLD.id IS NOT NEW.id
            OR OLD.release_id IS NOT NEW.release_id
            OR OLD.alias IS NOT NEW.alias
            OR OLD.alias_type IS NOT NEW.alias_type
            OR OLD.created_at IS NOT NEW.created_at
        THEN RAISE(ABORT, 'aliases immutable fields cannot change')
    END;

    SELECT CASE
        WHEN OLD.alias_type = 'version'
            AND (
                OLD.release_version_id IS NOT NEW.release_version_id
                OR OLD.updated_at IS NOT NEW.updated_at
            )
        THEN RAISE(ABORT, 'version aliases cannot move')
    END;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER aliases_no_delete
BEFORE DELETE ON aliases
BEGIN
    SELECT RAISE(ABORT, 'aliases are immutable');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER aliases_no_delete;
DROP TRIGGER aliases_guard_update;
DROP TRIGGER alias_movements_no_delete;
DROP TRIGGER alias_movements_no_update;
DROP TRIGGER publication_source_artifacts_no_terminal_insert;
DROP TRIGGER publication_source_artifacts_match_job_format_insert;
DROP TRIGGER publication_source_artifacts_no_delete;
DROP TRIGGER publication_source_artifacts_no_update;
DROP TRIGGER publication_jobs_no_delete;
DROP TRIGGER publication_jobs_guard_update;
DROP TRIGGER jobs_no_terminal_update;
DROP TRIGGER incus_image_materializations_no_delete;
DROP TRIGGER incus_image_materializations_guard_update;
DROP TRIGGER incus_image_materializations_qcow2_insert;
DROP TRIGGER image_variant_formats_no_delete;
DROP TRIGGER image_variant_formats_guard_update;
DROP TRIGGER cas_blobs_no_delete;
DROP TRIGGER cas_blobs_no_update;
DROP TRIGGER image_variants_no_delete;
DROP TRIGGER image_variants_guard_update;
DROP TRIGGER release_versions_no_delete;
DROP TRIGGER release_versions_guard_update;
DROP TRIGGER releases_no_delete;
DROP TRIGGER releases_guard_update;
