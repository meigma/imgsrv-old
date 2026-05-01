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
            OR OLD.simplestreams_architecture IS NOT NEW.simplestreams_architecture
            OR OLD.variant IS NOT NEW.variant
            OR OLD.description IS NOT NEW.description
            OR OLD.image_type IS NOT NEW.image_type
            OR OLD.simplestreams_serial IS NOT NEW.simplestreams_serial
            OR OLD.simplestreams_product_key IS NOT NEW.simplestreams_product_key
            OR OLD.incus_fingerprint IS NOT NEW.incus_fingerprint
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
CREATE TRIGGER image_variant_artifacts_no_update
BEFORE UPDATE ON image_variant_artifacts
BEGIN
    SELECT RAISE(ABORT, 'image_variant_artifacts are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER image_variant_artifacts_no_delete
BEFORE DELETE ON image_variant_artifacts
BEGIN
    SELECT RAISE(ABORT, 'image_variant_artifacts are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER publication_jobs_no_terminal_update
BEFORE UPDATE ON publication_jobs
WHEN OLD.state IN ('published', 'failed')
BEGIN
    SELECT RAISE(ABORT, 'terminal publication_jobs cannot change');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER publication_job_artifacts_no_update
BEFORE UPDATE ON publication_job_artifacts
BEGIN
    SELECT RAISE(ABORT, 'publication_job_artifacts are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER publication_job_artifacts_no_delete
BEFORE DELETE ON publication_job_artifacts
BEGIN
    SELECT RAISE(ABORT, 'publication_job_artifacts are immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER publication_job_artifacts_no_terminal_insert
BEFORE INSERT ON publication_job_artifacts
WHEN EXISTS (
    SELECT 1
    FROM publication_jobs
    WHERE id = NEW.job_id
        AND state IN ('published', 'failed')
)
BEGIN
    SELECT RAISE(ABORT, 'cannot add artifacts to terminal publication jobs');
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
DROP TRIGGER publication_job_artifacts_no_terminal_insert;
DROP TRIGGER publication_job_artifacts_no_delete;
DROP TRIGGER publication_job_artifacts_no_update;
DROP TRIGGER publication_jobs_no_terminal_update;
DROP TRIGGER image_variant_artifacts_no_delete;
DROP TRIGGER image_variant_artifacts_no_update;
DROP TRIGGER cas_blobs_no_delete;
DROP TRIGGER cas_blobs_no_update;
DROP TRIGGER image_variants_no_delete;
DROP TRIGGER image_variants_guard_update;
DROP TRIGGER release_versions_no_delete;
DROP TRIGGER release_versions_guard_update;
DROP TRIGGER releases_no_delete;
DROP TRIGGER releases_guard_update;
