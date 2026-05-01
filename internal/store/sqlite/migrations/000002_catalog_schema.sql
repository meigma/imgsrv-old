-- +goose Up
CREATE TABLE image_versions (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    version TEXT NOT NULL,
    architecture TEXT NOT NULL,
    simplestreams_architecture TEXT NOT NULL,
    variant TEXT NOT NULL,
    os TEXT,
    release TEXT,
    release_title TEXT,
    description TEXT,
    image_type TEXT NOT NULL CHECK (image_type = 'virtual-machine'),
    simplestreams_serial TEXT NOT NULL,
    simplestreams_product_key TEXT NOT NULL,
    incus_fingerprint TEXT NOT NULL,
    published_at TEXT NOT NULL,
    tombstoned_at TEXT,
    tombstone_reason TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE UNIQUE INDEX image_versions_identity_unique_idx
    ON image_versions (name, version, architecture, variant);

CREATE UNIQUE INDEX image_versions_product_key_unique_idx
    ON image_versions (simplestreams_product_key);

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

CREATE TABLE publication_jobs (
    id TEXT PRIMARY KEY,
    state TEXT NOT NULL CHECK (
        state IN ('received', 'validating', 'packaging', 'publishing', 'published', 'failed')
    ),
    progress_percent INTEGER NOT NULL DEFAULT 0 CHECK (
        progress_percent >= 0 AND progress_percent <= 100
    ),
    name TEXT NOT NULL,
    version TEXT NOT NULL,
    architecture TEXT NOT NULL,
    variant TEXT NOT NULL,
    staging_path TEXT NOT NULL,
    publish_metadata_json TEXT NOT NULL,
    image_version_id TEXT,
    failure_message TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    started_at TEXT,
    finished_at TEXT,
    FOREIGN KEY (image_version_id) REFERENCES image_versions (id)
);

CREATE UNIQUE INDEX publication_jobs_active_identity_unique_idx
    ON publication_jobs (name, version, architecture, variant)
    WHERE state IN ('received', 'validating', 'packaging', 'publishing');

CREATE TABLE publication_job_artifacts (
    job_id TEXT NOT NULL,
    artifact_type TEXT NOT NULL CHECK (artifact_type IN ('incus_metadata', 'root_disk')),
    source_filename TEXT NOT NULL,
    staging_path TEXT NOT NULL,
    source_sha256 TEXT NOT NULL,
    size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
    PRIMARY KEY (job_id, artifact_type),
    FOREIGN KEY (job_id) REFERENCES publication_jobs (id)
);

CREATE TABLE image_artifacts (
    image_version_id TEXT NOT NULL,
    artifact_type TEXT NOT NULL CHECK (artifact_type IN ('incus_metadata', 'root_disk')),
    blob_algorithm TEXT NOT NULL,
    blob_digest TEXT NOT NULL,
    source_sha256 TEXT NOT NULL,
    simplestreams_item_name TEXT NOT NULL,
    simplestreams_ftype TEXT NOT NULL,
    FOREIGN KEY (image_version_id) REFERENCES image_versions (id),
    FOREIGN KEY (blob_algorithm, blob_digest) REFERENCES cas_blobs (algorithm, digest)
);

CREATE UNIQUE INDEX image_artifacts_type_unique_idx
    ON image_artifacts (image_version_id, artifact_type);

CREATE UNIQUE INDEX image_artifacts_item_unique_idx
    ON image_artifacts (image_version_id, simplestreams_item_name);

CREATE TABLE aliases (
    alias TEXT PRIMARY KEY,
    alias_type TEXT NOT NULL CHECK (alias_type IN ('version', 'mutable')),
    image_version_id TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    FOREIGN KEY (image_version_id) REFERENCES image_versions (id)
);

CREATE TABLE alias_movements (
    id TEXT PRIMARY KEY,
    alias TEXT NOT NULL,
    from_image_version_id TEXT,
    to_image_version_id TEXT NOT NULL,
    job_id TEXT,
    moved_at TEXT NOT NULL,
    FOREIGN KEY (alias) REFERENCES aliases (alias),
    FOREIGN KEY (from_image_version_id) REFERENCES image_versions (id),
    FOREIGN KEY (to_image_version_id) REFERENCES image_versions (id),
    FOREIGN KEY (job_id) REFERENCES publication_jobs (id)
);

-- +goose Down
DROP TABLE alias_movements;
DROP TABLE aliases;
DROP INDEX image_artifacts_item_unique_idx;
DROP INDEX image_artifacts_type_unique_idx;
DROP TABLE image_artifacts;
DROP TABLE publication_job_artifacts;
DROP INDEX publication_jobs_active_identity_unique_idx;
DROP TABLE publication_jobs;
DROP INDEX cas_blobs_path_unique_idx;
DROP TABLE cas_blobs;
DROP INDEX image_versions_product_key_unique_idx;
DROP INDEX image_versions_identity_unique_idx;
DROP TABLE image_versions;
