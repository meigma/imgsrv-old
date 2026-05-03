---
title: Publishing Architecture
description: The write-side architecture for accepting, validating, and publishing image formats.
---

# Publishing Architecture

The publishing side of `imgsvr` accepts authenticated image format uploads and
turns them into immutable release versions and concrete image variants.
Publishing is intentionally narrow: the service accepts one supported format
today, records durable publication state, stores the uploaded format, optionally
materializes it for Incus, and exposes only published records through read
projections.

The write API is separate from read interfaces. Publishers use `/api/...`;
direct-download clients resolve formats through `/api/images/...`, and Incus
clients consume `/streams/v1/...` plus the CAS paths referenced by generated
simplestreams metadata.

## Upload Contract

V1 publishing accepts one stored image format:

- structured publish metadata
- a `qcow2` upload

The upload metadata is a product-owned input contract, not the simplestreams
schema. `imgsvr` uses it as the source model for validation, catalog records,
generated Incus metadata, and generated simplestreams metadata when requested.

Required identity fields are:

- `release_name`
- `version`
- `os`
- `architecture`
- `variant`

The service may also accept descriptive fields such as operating system,
release, release title, description, and requested aliases. These fields shape
what Incus users see after the image is published, but they do not replace the
immutable identity tuple.

V1 does not accept unified Incus image archives. Incus supports unified images as
a single tarball, usually `*.tar.xz`, containing metadata, the root filesystem or
VM root disk, and optional templates. Incus can import that format and uses it
internally when publishing images, but `imgsvr` starts with direct `qcow2`
uploads plus generated metadata because that keeps the catalog format model
small while still allowing an Incus/simple-streams materialization.

Unified archive support can be added later as a separate input adapter. It should
not change the catalog identity model or publication invariant.

## Metadata Responsibility

Publishers provide structured image metadata. `imgsvr` generates the Incus
metadata tarball only when the publisher requests an Incus materialization.
Publishing a `qcow2` with no materializations creates a directly downloadable
format and does not make the image visible to Incus.

Keeping metadata authoring outside `imgsvr` preserves the service boundary:
`imgsvr` is an image publishing service, not an image-building tool. Generated
Incus metadata is a publication materialization derived from publisher metadata,
not a separate uploaded artifact in v1.

## Write API

The initial write API is:

```text
POST /api/images
GET  /api/uploads/{upload_session_id}
GET  /api/jobs/{job_id}
```

`POST /api/images` accepts JSON publish metadata and creates a durable upload
session. It returns `202 Accepted` with the upload session ID, the tus creation
URL, the required tus metadata header value, and the session expiration. It does
not create a publication job and it does not receive image bytes directly.

The client sends bytes to `/api/uploads/tus/` using the tus protocol. The tus
creation request includes the imgsrv upload session ID in tus metadata; imgsrv
validates that session and forces the tus upload ID to match it. After tusd
reports completion, imgsrv claims the local tus file into working storage,
records an accepted source artifact, and queues a publication job. `GET
/api/uploads/{upload_session_id}` reports upload-session state and links to the
job once one exists. It does not hold a request open while validation, hashing,
fingerprint calculation, CAS promotion, and catalog publication run.

`GET /api/jobs/{job_id}` is the generic job lookup surface. For publication
jobs, the response includes publication-specific identity, accepted source
metadata, and result details in job-kind-specific data.

Resumable uploads add a durable upload-session boundary before publication
jobs. A tus upload session is mutable transport state owned by `tusd`; the
publication job is not created until imgsrv claims a completed upload into its
working directory and records an accepted source artifact. Tus finish hooks may
wake imgsrv to attempt that claim, but hooks are not the durable source of truth.
The same claim path must also be safe to run from startup and periodic
reconciliation.

Published images and formats are read back through the direct-download API:

```text
GET /api/images/{release}/{version-or-alias}/{os}/{architecture}/{variant}
GET /api/images/{release}/{version-or-alias}/{os}/{architecture}/{variant}/formats
GET /api/images/{release}/{version-or-alias}/{os}/{architecture}/{variant}/formats/{format}
GET /api/images/{release}/{version-or-alias}/{os}/{architecture}/{variant}/formats/{format}/download
```

If `{version-or-alias}` is mutable, responses include the resolved immutable
release version.

## Jobs

Publication runs asynchronously after upload as the first durable job kind. V1
keeps the worker in the same Go binary as the API server, with one active
publication by default and durable job state in the selected catalog store.

Expected job states are:

- `queued`
- `running`
- `succeeded`
- `failed`

Publication jobs expose progress detail through these phases:

- `received`
- `validating`
- `packaging`
- `publishing`
- `published`

The generic state is the durable execution contract. The phase is workflow
detail for resumability and client feedback, not a requirement that every
internal implementation step has its own subsystem.

## Publication Flow

The publication flow is:

1. Validate JSON publish metadata.
2. Create or resume a durable upload session for mutable upload transport.
3. Let local tusd write image bytes only to local upload scratch.
4. Claim a completed tus upload into the imgsrv-owned local working directory and
   record an accepted source artifact with a typed source location.
5. Compute and record the accepted source digest from the working file.
6. If requested, generate the Incus metadata blob and compute the Incus
   fingerprint from metadata plus `qcow2` bytes.
7. Store finalized blobs in CAS.
8. Create or find the release and release version, insert or reuse the concrete
   image variant and format, insert the optional Incus materialization, apply
   release-version aliases, store the publication result IDs, and mark the
   generic job `succeeded` with phase `published` in one catalog-store
   transaction.

Only committed catalog records may appear in generated read responses. If any
step fails, the previous published catalog remains intact and the job is marked
`failed` with enough detail for a publisher to understand whether retry or
manual cleanup is appropriate.

The storage boundary is intentionally three-stage: upload sessions are transport
state, accepted source artifacts are durable internal source state with typed
locations, and CAS blobs are immutable published-byte storage. Publication code
should consume accepted source artifacts rather than treating local working
or upload-backend paths as durable job fields.

When resumable uploads are enabled, upload sessions and working sources are
local-filesystem concerns. Remote storage is a publication sink, not the place
where validation, packaging, or source digesting runs. A deployment may publish
to local CAS, NFS, S3, or another supported sink after local processing, but v1
does not mix upload-session processing across `tusd` object backends and imgsrv
local working state.

## Idempotency And Conflicts

The generic job table carries an `active_key` concurrency hook. For
publication, the active key is an unambiguous encoding of `(release_name,
version, os, architecture, variant, format)` and identifies one active
publication job. The tuple without `format` identifies the logical image
variant. The pair `(release_name, version)` identifies the logical release
version that can carry multiple concrete variants.

Uploading the same concrete tuple with the same content should be idempotent and
return the existing variant or job record. Uploading the same tuple with
different content returns `409 Conflict`. Uploading another architecture for the
same release version is allowed.

Incus materialization is optional at publication time. An omitted or empty
materialization request means direct-download only. If an Incus materialization
already exists for the stored format, publishing the same generated metadata and
fingerprint is idempotent; different generated materialization content is a
conflict.

The publisher-facing `architecture` value may use operator terms such as
`x86_64`; `imgsvr` normalizes it when generating simplestreams output, such as
`amd64`.

The publisher-facing `version` is also converted into a simplestreams serial.
The emitted serial must begin with `YYYYMMDD` because Incus interprets the first
eight characters as the image date.

## Publish-Time Aliases

Upload metadata may include aliases. The worker applies those aliases as part of
the publish transaction, while still modeling them as catalog records separate
from concrete image variants. Aliases target release versions: version aliases
are immutable, and mutable aliases such as `stable` can move to another release
version.

This keeps the first publisher workflow ergonomic without weakening the catalog
model. A dedicated alias-management API can be added later if alias movement
needs to happen independently of image publication.

## Security Boundary

Publishing APIs are authenticated. V1 should use a strong bearer token or mTLS.
The service must not accept caller-selected output paths. Upload size and format
validation happens before publication work proceeds far enough to affect the
published catalog.

The write API records source digests and derived format/materialization digests
so later responses can explain what was accepted and what was published.
