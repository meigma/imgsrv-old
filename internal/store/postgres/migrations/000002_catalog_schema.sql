-- +goose Up
CREATE TABLE releases (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    title TEXT,
    description TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE UNIQUE INDEX releases_name_unique_idx
    ON releases (name);

CREATE TABLE release_versions (
    id TEXT PRIMARY KEY,
    release_id TEXT NOT NULL,
    version TEXT NOT NULL,
    published_at TEXT NOT NULL,
    tombstoned_at TEXT,
    tombstone_reason TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    FOREIGN KEY (release_id) REFERENCES releases (id)
);

CREATE UNIQUE INDEX release_versions_identity_unique_idx
    ON release_versions (release_id, version);

CREATE TABLE image_variants (
    id TEXT PRIMARY KEY,
    release_version_id TEXT NOT NULL,
    os TEXT NOT NULL,
    os_release TEXT,
    architecture TEXT NOT NULL,
    variant TEXT NOT NULL,
    description TEXT,
    published_at TEXT NOT NULL,
    tombstoned_at TEXT,
    tombstone_reason TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    FOREIGN KEY (release_version_id) REFERENCES release_versions (id)
);

CREATE UNIQUE INDEX image_variants_identity_unique_idx
    ON image_variants (release_version_id, os, architecture, variant);

CREATE TABLE cas_blobs (
    algorithm TEXT NOT NULL CHECK (algorithm = 'sha256'),
    digest TEXT NOT NULL,
    size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
    cas_path TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (algorithm, digest)
);

CREATE UNIQUE INDEX cas_blobs_path_unique_idx
    ON cas_blobs (cas_path);

CREATE TABLE image_variant_formats (
    id TEXT PRIMARY KEY,
    image_variant_id TEXT NOT NULL,
    format TEXT NOT NULL CHECK (format IN ('qcow2')),
    blob_algorithm TEXT NOT NULL,
    blob_digest TEXT NOT NULL,
    source_sha256 TEXT NOT NULL,
    source_filename TEXT NOT NULL,
    published_at TEXT NOT NULL,
    tombstoned_at TEXT,
    tombstone_reason TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    FOREIGN KEY (image_variant_id) REFERENCES image_variants (id),
    FOREIGN KEY (blob_algorithm, blob_digest) REFERENCES cas_blobs (algorithm, digest)
);

CREATE UNIQUE INDEX image_variant_formats_type_unique_idx
    ON image_variant_formats (image_variant_id, format);

CREATE TABLE incus_image_materializations (
    id TEXT PRIMARY KEY,
    image_format_id TEXT NOT NULL,
    metadata_blob_algorithm TEXT NOT NULL,
    metadata_blob_digest TEXT NOT NULL,
    metadata_source_sha256 TEXT NOT NULL,
    simplestreams_architecture TEXT NOT NULL,
    simplestreams_serial TEXT NOT NULL,
    simplestreams_product_key TEXT NOT NULL,
    incus_fingerprint TEXT NOT NULL,
    published_at TEXT NOT NULL,
    tombstoned_at TEXT,
    tombstone_reason TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    FOREIGN KEY (image_format_id) REFERENCES image_variant_formats (id),
    FOREIGN KEY (metadata_blob_algorithm, metadata_blob_digest) REFERENCES cas_blobs (algorithm, digest)
);

CREATE UNIQUE INDEX incus_image_materializations_format_unique_idx
    ON incus_image_materializations (image_format_id);

CREATE UNIQUE INDEX incus_image_materializations_product_key_unique_idx
    ON incus_image_materializations (simplestreams_product_key);

CREATE TABLE jobs (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('publication')),
    state TEXT NOT NULL CHECK (
        state IN ('queued', 'running', 'succeeded', 'failed')
    ),
    phase TEXT NOT NULL CHECK (
        phase IN ('received', 'validating', 'packaging', 'publishing', 'published')
    ),
    progress_percent INTEGER NOT NULL DEFAULT 0 CHECK (
        progress_percent >= 0 AND progress_percent <= 100
    ),
    active_key TEXT NOT NULL,
    failure_message TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    started_at TEXT,
    finished_at TEXT
);

CREATE UNIQUE INDEX jobs_active_key_unique_idx
    ON jobs (kind, active_key)
    WHERE state IN ('queued', 'running');

CREATE TABLE publication_jobs (
    job_id TEXT PRIMARY KEY,
    release_name TEXT NOT NULL,
    version TEXT NOT NULL,
    os TEXT NOT NULL,
    architecture TEXT NOT NULL,
    variant TEXT NOT NULL,
    format TEXT NOT NULL CHECK (format IN ('qcow2')),
    publish_metadata_json TEXT NOT NULL,
    image_variant_id TEXT,
    image_format_id TEXT,
    FOREIGN KEY (job_id) REFERENCES jobs (id),
    FOREIGN KEY (image_variant_id) REFERENCES image_variants (id),
    FOREIGN KEY (image_format_id) REFERENCES image_variant_formats (id)
);

CREATE TABLE publication_source_artifacts (
    job_id TEXT NOT NULL,
    format TEXT NOT NULL CHECK (format IN ('qcow2')),
    source_filename TEXT NOT NULL,
    source_location_kind TEXT NOT NULL CHECK (source_location_kind IN ('pending_image')),
    source_location_value TEXT NOT NULL,
    source_sha256 TEXT NOT NULL,
    size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
    PRIMARY KEY (job_id, format),
    FOREIGN KEY (job_id) REFERENCES publication_jobs (job_id)
);

CREATE TABLE upload_sessions (
    id TEXT PRIMARY KEY,
    backend_kind TEXT NOT NULL CHECK (backend_kind IN ('multipart', 'tus')),
    backend_id TEXT NOT NULL,
    state TEXT NOT NULL CHECK (
        state IN ('uploading', 'finished_unclaimed', 'claiming', 'claimed', 'abandoned')
    ),
    release_name TEXT NOT NULL,
    version TEXT NOT NULL,
    os TEXT NOT NULL,
    architecture TEXT NOT NULL,
    variant TEXT NOT NULL,
    format TEXT NOT NULL CHECK (format IN ('qcow2')),
    publish_metadata_json TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    job_id TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CHECK (
        (state = 'claimed' AND job_id IS NOT NULL)
        OR (state <> 'claimed' AND job_id IS NULL)
    ),
    FOREIGN KEY (job_id) REFERENCES jobs (id)
);

CREATE UNIQUE INDEX upload_sessions_backend_ref_unique_idx
    ON upload_sessions (backend_kind, backend_id);

CREATE INDEX upload_sessions_reconcile_idx
    ON upload_sessions (state, expires_at, created_at, id);

CREATE TABLE aliases (
    id TEXT PRIMARY KEY,
    release_id TEXT NOT NULL,
    alias TEXT NOT NULL,
    alias_type TEXT NOT NULL CHECK (alias_type IN ('version', 'mutable')),
    release_version_id TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    FOREIGN KEY (release_id) REFERENCES releases (id),
    FOREIGN KEY (release_version_id) REFERENCES release_versions (id)
);

CREATE UNIQUE INDEX aliases_release_alias_unique_idx
    ON aliases (release_id, alias);

CREATE TABLE alias_movements (
    id TEXT PRIMARY KEY,
    alias_id TEXT NOT NULL,
    from_release_version_id TEXT,
    to_release_version_id TEXT NOT NULL,
    job_id TEXT,
    moved_at TEXT NOT NULL,
    FOREIGN KEY (alias_id) REFERENCES aliases (id),
    FOREIGN KEY (from_release_version_id) REFERENCES release_versions (id),
    FOREIGN KEY (to_release_version_id) REFERENCES release_versions (id),
    FOREIGN KEY (job_id) REFERENCES jobs (id)
);

-- +goose Down
DROP TABLE alias_movements;
DROP INDEX aliases_release_alias_unique_idx;
DROP TABLE aliases;
DROP INDEX upload_sessions_reconcile_idx;
DROP INDEX upload_sessions_backend_ref_unique_idx;
DROP TABLE upload_sessions;
DROP TABLE publication_source_artifacts;
DROP TABLE publication_jobs;
DROP INDEX jobs_active_key_unique_idx;
DROP TABLE jobs;
DROP INDEX incus_image_materializations_product_key_unique_idx;
DROP INDEX incus_image_materializations_format_unique_idx;
DROP TABLE incus_image_materializations;
DROP INDEX image_variant_formats_type_unique_idx;
DROP TABLE image_variant_formats;
DROP INDEX cas_blobs_path_unique_idx;
DROP TABLE cas_blobs;
DROP INDEX image_variants_identity_unique_idx;
DROP TABLE image_variants;
DROP INDEX release_versions_identity_unique_idx;
DROP TABLE release_versions;
DROP INDEX releases_name_unique_idx;
DROP TABLE releases;
