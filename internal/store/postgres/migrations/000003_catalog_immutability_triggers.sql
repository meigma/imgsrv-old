-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION reject_change() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    RAISE EXCEPTION '%', TG_ARGV[0] USING ERRCODE = '23514';
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION releases_guard_update() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.id IS DISTINCT FROM NEW.id
        OR OLD.name IS DISTINCT FROM NEW.name
        OR OLD.created_at IS DISTINCT FROM NEW.created_at
    THEN
        RAISE EXCEPTION 'releases immutable fields cannot change' USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER releases_guard_update
BEFORE UPDATE ON releases
FOR EACH ROW
EXECUTE FUNCTION releases_guard_update();

CREATE TRIGGER releases_no_delete
BEFORE DELETE ON releases
FOR EACH ROW
EXECUTE FUNCTION reject_change('releases cannot be deleted');

-- +goose StatementBegin
CREATE FUNCTION release_versions_guard_update() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.tombstoned_at IS NOT NULL THEN
        RAISE EXCEPTION 'tombstoned release_versions cannot change' USING ERRCODE = '23514';
    END IF;

    IF OLD.id IS DISTINCT FROM NEW.id
        OR OLD.release_id IS DISTINCT FROM NEW.release_id
        OR OLD.version IS DISTINCT FROM NEW.version
        OR OLD.published_at IS DISTINCT FROM NEW.published_at
        OR OLD.created_at IS DISTINCT FROM NEW.created_at
        OR OLD.updated_at IS DISTINCT FROM NEW.updated_at
    THEN
        RAISE EXCEPTION 'release_versions immutable fields cannot change' USING ERRCODE = '23514';
    END IF;

    IF NOT (
        OLD.tombstoned_at IS NULL
        AND OLD.tombstone_reason IS NULL
        AND NEW.tombstoned_at IS NOT NULL
        AND NEW.tombstone_reason IS NOT NULL
    ) THEN
        RAISE EXCEPTION 'invalid release_versions tombstone update' USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER release_versions_guard_update
BEFORE UPDATE ON release_versions
FOR EACH ROW
EXECUTE FUNCTION release_versions_guard_update();

CREATE TRIGGER release_versions_no_delete
BEFORE DELETE ON release_versions
FOR EACH ROW
EXECUTE FUNCTION reject_change('release_versions are immutable');

-- +goose StatementBegin
CREATE FUNCTION image_variants_guard_update() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.tombstoned_at IS NOT NULL THEN
        RAISE EXCEPTION 'tombstoned image_variants cannot change' USING ERRCODE = '23514';
    END IF;

    IF OLD.id IS DISTINCT FROM NEW.id
        OR OLD.release_version_id IS DISTINCT FROM NEW.release_version_id
        OR OLD.os IS DISTINCT FROM NEW.os
        OR OLD.os_release IS DISTINCT FROM NEW.os_release
        OR OLD.architecture IS DISTINCT FROM NEW.architecture
        OR OLD.variant IS DISTINCT FROM NEW.variant
        OR OLD.description IS DISTINCT FROM NEW.description
        OR OLD.published_at IS DISTINCT FROM NEW.published_at
        OR OLD.created_at IS DISTINCT FROM NEW.created_at
        OR OLD.updated_at IS DISTINCT FROM NEW.updated_at
    THEN
        RAISE EXCEPTION 'image_variants immutable fields cannot change' USING ERRCODE = '23514';
    END IF;

    IF NOT (
        OLD.tombstoned_at IS NULL
        AND OLD.tombstone_reason IS NULL
        AND NEW.tombstoned_at IS NOT NULL
        AND NEW.tombstone_reason IS NOT NULL
    ) THEN
        RAISE EXCEPTION 'invalid image_variants tombstone update' USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER image_variants_guard_update
BEFORE UPDATE ON image_variants
FOR EACH ROW
EXECUTE FUNCTION image_variants_guard_update();

CREATE TRIGGER image_variants_no_delete
BEFORE DELETE ON image_variants
FOR EACH ROW
EXECUTE FUNCTION reject_change('image_variants are immutable');

CREATE TRIGGER cas_blobs_no_update
BEFORE UPDATE ON cas_blobs
FOR EACH ROW
EXECUTE FUNCTION reject_change('cas_blobs are immutable');

CREATE TRIGGER cas_blobs_no_delete
BEFORE DELETE ON cas_blobs
FOR EACH ROW
EXECUTE FUNCTION reject_change('cas_blobs are immutable');

-- +goose StatementBegin
CREATE FUNCTION image_variant_formats_guard_update() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.tombstoned_at IS NOT NULL THEN
        RAISE EXCEPTION 'tombstoned image_variant_formats cannot change' USING ERRCODE = '23514';
    END IF;

    IF OLD.id IS DISTINCT FROM NEW.id
        OR OLD.image_variant_id IS DISTINCT FROM NEW.image_variant_id
        OR OLD.format IS DISTINCT FROM NEW.format
        OR OLD.blob_algorithm IS DISTINCT FROM NEW.blob_algorithm
        OR OLD.blob_digest IS DISTINCT FROM NEW.blob_digest
        OR OLD.source_sha256 IS DISTINCT FROM NEW.source_sha256
        OR OLD.source_filename IS DISTINCT FROM NEW.source_filename
        OR OLD.published_at IS DISTINCT FROM NEW.published_at
        OR OLD.created_at IS DISTINCT FROM NEW.created_at
        OR OLD.updated_at IS DISTINCT FROM NEW.updated_at
    THEN
        RAISE EXCEPTION 'image_variant_formats immutable fields cannot change' USING ERRCODE = '23514';
    END IF;

    IF NOT (
        OLD.tombstoned_at IS NULL
        AND OLD.tombstone_reason IS NULL
        AND NEW.tombstoned_at IS NOT NULL
        AND NEW.tombstone_reason IS NOT NULL
    ) THEN
        RAISE EXCEPTION 'invalid image_variant_formats tombstone update' USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER image_variant_formats_guard_update
BEFORE UPDATE ON image_variant_formats
FOR EACH ROW
EXECUTE FUNCTION image_variant_formats_guard_update();

CREATE TRIGGER image_variant_formats_no_delete
BEFORE DELETE ON image_variant_formats
FOR EACH ROW
EXECUTE FUNCTION reject_change('image_variant_formats are immutable');

-- +goose StatementBegin
CREATE FUNCTION incus_image_materializations_qcow2_insert() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM image_variant_formats
        WHERE id = NEW.image_format_id
            AND format = 'qcow2'
    ) THEN
        RAISE EXCEPTION 'incus materializations require qcow2 image formats' USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER incus_image_materializations_qcow2_insert
BEFORE INSERT ON incus_image_materializations
FOR EACH ROW
EXECUTE FUNCTION incus_image_materializations_qcow2_insert();

-- +goose StatementBegin
CREATE FUNCTION incus_image_materializations_guard_update() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.tombstoned_at IS NOT NULL THEN
        RAISE EXCEPTION 'tombstoned incus_image_materializations cannot change' USING ERRCODE = '23514';
    END IF;

    IF OLD.id IS DISTINCT FROM NEW.id
        OR OLD.image_format_id IS DISTINCT FROM NEW.image_format_id
        OR OLD.metadata_blob_algorithm IS DISTINCT FROM NEW.metadata_blob_algorithm
        OR OLD.metadata_blob_digest IS DISTINCT FROM NEW.metadata_blob_digest
        OR OLD.metadata_source_sha256 IS DISTINCT FROM NEW.metadata_source_sha256
        OR OLD.simplestreams_architecture IS DISTINCT FROM NEW.simplestreams_architecture
        OR OLD.simplestreams_serial IS DISTINCT FROM NEW.simplestreams_serial
        OR OLD.simplestreams_product_key IS DISTINCT FROM NEW.simplestreams_product_key
        OR OLD.incus_fingerprint IS DISTINCT FROM NEW.incus_fingerprint
        OR OLD.published_at IS DISTINCT FROM NEW.published_at
        OR OLD.created_at IS DISTINCT FROM NEW.created_at
        OR OLD.updated_at IS DISTINCT FROM NEW.updated_at
    THEN
        RAISE EXCEPTION 'incus_image_materializations immutable fields cannot change' USING ERRCODE = '23514';
    END IF;

    IF NOT (
        OLD.tombstoned_at IS NULL
        AND OLD.tombstone_reason IS NULL
        AND NEW.tombstoned_at IS NOT NULL
        AND NEW.tombstone_reason IS NOT NULL
    ) THEN
        RAISE EXCEPTION 'invalid incus_image_materializations tombstone update' USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER incus_image_materializations_guard_update
BEFORE UPDATE ON incus_image_materializations
FOR EACH ROW
EXECUTE FUNCTION incus_image_materializations_guard_update();

CREATE TRIGGER incus_image_materializations_no_delete
BEFORE DELETE ON incus_image_materializations
FOR EACH ROW
EXECUTE FUNCTION reject_change('incus_image_materializations are immutable');

CREATE TRIGGER jobs_no_terminal_update
BEFORE UPDATE ON jobs
FOR EACH ROW
WHEN (OLD.state IN ('succeeded', 'failed'))
EXECUTE FUNCTION reject_change('terminal jobs cannot change');

-- +goose StatementBegin
CREATE FUNCTION publication_jobs_guard_update() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.job_id IS DISTINCT FROM NEW.job_id
        OR OLD.release_name IS DISTINCT FROM NEW.release_name
        OR OLD.version IS DISTINCT FROM NEW.version
        OR OLD.os IS DISTINCT FROM NEW.os
        OR OLD.architecture IS DISTINCT FROM NEW.architecture
        OR OLD.variant IS DISTINCT FROM NEW.variant
        OR OLD.format IS DISTINCT FROM NEW.format
        OR OLD.publish_metadata_json IS DISTINCT FROM NEW.publish_metadata_json
    THEN
        RAISE EXCEPTION 'publication_jobs immutable fields cannot change' USING ERRCODE = '23514';
    END IF;

    IF EXISTS (
        SELECT 1
        FROM jobs
        WHERE id = OLD.job_id
            AND state IN ('succeeded', 'failed')
    ) THEN
        RAISE EXCEPTION 'terminal publication_jobs cannot change' USING ERRCODE = '23514';
    END IF;

    IF OLD.image_variant_id IS NOT NULL
        AND OLD.image_variant_id IS DISTINCT FROM NEW.image_variant_id
    THEN
        RAISE EXCEPTION 'publication_jobs image result cannot change' USING ERRCODE = '23514';
    END IF;

    IF OLD.image_format_id IS NOT NULL
        AND OLD.image_format_id IS DISTINCT FROM NEW.image_format_id
    THEN
        RAISE EXCEPTION 'publication_jobs format result cannot change' USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER publication_jobs_guard_update
BEFORE UPDATE ON publication_jobs
FOR EACH ROW
EXECUTE FUNCTION publication_jobs_guard_update();

CREATE TRIGGER publication_jobs_no_delete
BEFORE DELETE ON publication_jobs
FOR EACH ROW
EXECUTE FUNCTION reject_change('publication_jobs are immutable');

CREATE TRIGGER publication_source_artifacts_no_update
BEFORE UPDATE ON publication_source_artifacts
FOR EACH ROW
EXECUTE FUNCTION reject_change('publication_source_artifacts are immutable');

CREATE TRIGGER publication_source_artifacts_no_delete
BEFORE DELETE ON publication_source_artifacts
FOR EACH ROW
EXECUTE FUNCTION reject_change('publication_source_artifacts are immutable');

-- +goose StatementBegin
CREATE FUNCTION publication_source_artifacts_match_job_format_insert() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM publication_jobs
        WHERE job_id = NEW.job_id
            AND format = NEW.format
    ) THEN
        RAISE EXCEPTION 'publication source artifacts must match publication job format' USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER publication_source_artifacts_match_job_format_insert
BEFORE INSERT ON publication_source_artifacts
FOR EACH ROW
EXECUTE FUNCTION publication_source_artifacts_match_job_format_insert();

-- +goose StatementBegin
CREATE FUNCTION publication_source_artifacts_no_terminal_insert() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM jobs
        WHERE id = NEW.job_id
            AND state IN ('succeeded', 'failed')
    ) THEN
        RAISE EXCEPTION 'cannot add source artifacts to terminal publication jobs' USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER publication_source_artifacts_no_terminal_insert
BEFORE INSERT ON publication_source_artifacts
FOR EACH ROW
EXECUTE FUNCTION publication_source_artifacts_no_terminal_insert();

CREATE TRIGGER alias_movements_no_update
BEFORE UPDATE ON alias_movements
FOR EACH ROW
EXECUTE FUNCTION reject_change('alias_movements are immutable');

CREATE TRIGGER alias_movements_no_delete
BEFORE DELETE ON alias_movements
FOR EACH ROW
EXECUTE FUNCTION reject_change('alias_movements are immutable');

-- +goose StatementBegin
CREATE FUNCTION aliases_guard_update() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF OLD.id IS DISTINCT FROM NEW.id
        OR OLD.release_id IS DISTINCT FROM NEW.release_id
        OR OLD.alias IS DISTINCT FROM NEW.alias
        OR OLD.alias_type IS DISTINCT FROM NEW.alias_type
        OR OLD.created_at IS DISTINCT FROM NEW.created_at
    THEN
        RAISE EXCEPTION 'aliases immutable fields cannot change' USING ERRCODE = '23514';
    END IF;

    IF OLD.alias_type = 'version'
        AND (
            OLD.release_version_id IS DISTINCT FROM NEW.release_version_id
            OR OLD.updated_at IS DISTINCT FROM NEW.updated_at
        )
    THEN
        RAISE EXCEPTION 'version aliases cannot move' USING ERRCODE = '23514';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER aliases_guard_update
BEFORE UPDATE ON aliases
FOR EACH ROW
EXECUTE FUNCTION aliases_guard_update();

CREATE TRIGGER aliases_no_delete
BEFORE DELETE ON aliases
FOR EACH ROW
EXECUTE FUNCTION reject_change('aliases are immutable');

-- +goose Down
DROP TRIGGER aliases_no_delete ON aliases;
DROP TRIGGER aliases_guard_update ON aliases;
DROP FUNCTION aliases_guard_update();
DROP TRIGGER alias_movements_no_delete ON alias_movements;
DROP TRIGGER alias_movements_no_update ON alias_movements;
DROP TRIGGER publication_source_artifacts_no_terminal_insert ON publication_source_artifacts;
DROP FUNCTION publication_source_artifacts_no_terminal_insert();
DROP TRIGGER publication_source_artifacts_match_job_format_insert ON publication_source_artifacts;
DROP FUNCTION publication_source_artifacts_match_job_format_insert();
DROP TRIGGER publication_source_artifacts_no_delete ON publication_source_artifacts;
DROP TRIGGER publication_source_artifacts_no_update ON publication_source_artifacts;
DROP TRIGGER publication_jobs_no_delete ON publication_jobs;
DROP TRIGGER publication_jobs_guard_update ON publication_jobs;
DROP FUNCTION publication_jobs_guard_update();
DROP TRIGGER jobs_no_terminal_update ON jobs;
DROP TRIGGER incus_image_materializations_no_delete ON incus_image_materializations;
DROP TRIGGER incus_image_materializations_guard_update ON incus_image_materializations;
DROP FUNCTION incus_image_materializations_guard_update();
DROP TRIGGER incus_image_materializations_qcow2_insert ON incus_image_materializations;
DROP FUNCTION incus_image_materializations_qcow2_insert();
DROP TRIGGER image_variant_formats_no_delete ON image_variant_formats;
DROP TRIGGER image_variant_formats_guard_update ON image_variant_formats;
DROP FUNCTION image_variant_formats_guard_update();
DROP TRIGGER cas_blobs_no_delete ON cas_blobs;
DROP TRIGGER cas_blobs_no_update ON cas_blobs;
DROP TRIGGER image_variants_no_delete ON image_variants;
DROP TRIGGER image_variants_guard_update ON image_variants;
DROP FUNCTION image_variants_guard_update();
DROP TRIGGER release_versions_no_delete ON release_versions;
DROP TRIGGER release_versions_guard_update ON release_versions;
DROP FUNCTION release_versions_guard_update();
DROP TRIGGER releases_no_delete ON releases;
DROP TRIGGER releases_guard_update ON releases;
DROP FUNCTION releases_guard_update();
DROP FUNCTION reject_change();
