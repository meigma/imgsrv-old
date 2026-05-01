---
title: Publishing Architecture
description: The write-side architecture for accepting, validating, and publishing Incus images.
---

# Publishing Architecture

The publishing side of `imgsvr` accepts authenticated Incus image uploads and
turns them into immutable release versions and concrete image variants.
Publishing is intentionally narrow: the service accepts Incus image inputs,
records durable publication state, stores image artifacts, and exposes only
published records through the read projection.

The write API is separate from the simplestreams read interface. Publishers use
`/api/...`; Incus clients consume `/streams/v1/...` and `/cas/...`.

## Upload Contract

V1 publishing accepts split Incus VM image inputs:

- structured publish metadata
- an Incus metadata tarball, emitted as `incus.tar.xz`
- a qcow2 root disk, emitted as `disk.qcow2` with simplestreams file type
  `disk-kvm.img`

The upload metadata is a product-owned input contract, not the simplestreams
schema. `imgsvr` uses it as the source model for validation, catalog records,
and generated simplestreams metadata.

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
internally when publishing images, but `imgsvr` starts with split VM inputs
because they map directly to the simplestreams metadata tarball and root disk
items that the service publishes.

Unified archive support can be added later as a separate input adapter. It should
not change the catalog identity model or publication invariant.

## Metadata Responsibility

Publishers provide the Incus metadata tarball. `imgsvr` validates and publishes
that metadata, but it does not generate Incus metadata from a bare qcow2 disk in
v1.

Keeping metadata authoring outside `imgsvr` preserves the service boundary:
`imgsvr` is an image publishing service, not an image-building or image-authoring
tool.

## Write API

The initial write API is:

```text
POST /api/images
GET  /api/images/{image_variant_id}
GET  /api/jobs/{job_id}
```

`POST /api/images` accepts publish metadata and image files. It returns
`202 Accepted` after the upload is durably staged and a publication job exists.
It does not hold the request open while validation, hashing, fingerprint
calculation, CAS promotion, and catalog publication run.

`GET /api/images/{image_variant_id}` returns the concrete image variant, release
version alias state, artifact URLs, digests, the Incus fingerprint, and the
latest publication job state.

`GET /api/jobs/{job_id}` returns publication progress and failure details.

## Publication Jobs

Publication runs asynchronously after upload. V1 keeps the worker in the same Go
binary as the API server, with one active publication by default and durable job
state in SQLite.

Expected job states are:

- `received`
- `validating`
- `packaging`
- `publishing`
- `published`
- `failed`

These states are an architectural contract for resumability and client feedback,
not a requirement that every internal implementation step has its own subsystem.

## Publication Flow

The publication flow is:

1. Validate publish metadata and image files.
2. Write uploaded files under a staging path.
3. Compute artifact digests and the Incus image fingerprint.
4. Store finalized blobs in CAS.
5. Create or find the release and release version, insert or reuse the concrete
   image variant, apply release-version aliases, and update the job in one
   SQLite transaction.
6. Mark the job `published`.

Only `published` records may appear in generated simplestreams responses. If any
step fails, the previous published catalog remains intact and the job is marked
`failed` with enough detail for a publisher to understand whether retry or
manual cleanup is appropriate.

## Idempotency And Conflicts

The tuple `(release_name, version, os, architecture, variant)` identifies one
immutable concrete image variant. The pair `(release_name, version)` identifies
the logical release version that can carry multiple concrete variants.

Uploading the same concrete tuple with the same content should be idempotent and
return the existing variant or job record. Uploading the same tuple with
different content returns `409 Conflict`. Uploading another architecture for the
same release version is allowed.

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

The write API records source digests and derived artifact digests so later
responses can explain what was accepted and what was published.

## Open Questions

No open questions remain for the v1 publishing architecture.
