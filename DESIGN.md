# imgsrv Design Draft

Status: superseded historical draft.

This document records the initial Incus-focused design sketch. It is not the
current product architecture. Use the architecture docs under
`docs/docs/architecture/` for the active design, which now treats `imgsrv` as a
disk image artifact server with optional consumer materializations.

`imgsrv` is an Incus image publishing service. It accepts authenticated image
uploads, records immutable image versions, stores image files in a
content-addressed store, and exposes a simplestreams-compatible read interface
that Incus can consume as a remote image server.

The service is not a general-purpose artifact registry. Its contract is narrow:

- accept Incus image inputs through an authenticated API
- make published versions immutable
- support mutable aliases as convenience pointers
- serve generated simplestreams metadata and immutable image blobs over HTTPS

## Core Model

`imgsrv` owns two things:

- a catalog of published image versions
- a content-addressed blob store for image files

```text
upload metadata + Incus image files
        |
        v
  immutable image version
        |
        +--> CAS blobs
        |      - Incus metadata tarball
        |      - Incus root file
        |
        +--> dynamic simplestreams JSON
```

The Incus `index.json` and `images.json` paths are generated HTTP responses
that look like normal simplestreams files. Incus does not need them to be
literal files on disk. Large image downloads point at immutable CAS paths that
can be served efficiently by a reverse proxy or static-file server.

## Runtime Shape

Recommended v1 deployment:

```text
publisher/client
    |
    | POST /api/images
    v
imgsrv
    |-- read/write --> PostgreSQL catalog
    |
    +-- read/write --> data volume
                       |
                       +-- staging/jobs/...
                       +-- cas/sha256/...

reverse proxy
    |
    +-- /api/...                     -> imgsrv
    +-- /streams/v1/index.json       -> imgsrv
    +-- /streams/v1/images.json      -> imgsrv
    +-- /cas/sha256/...              -> static CAS files
```

The Go service owns validation, publication, job state, dynamic index
generation, and mutation. A reverse proxy can own TLS, large static downloads,
range requests, access logs, and routing.

## Non-Goals

- Do not build a full OCI registry.
- Do not replace Incus' image model.
- Do not expose caller-selected filesystem paths.
- Do not support multi-tenant policy in v1.
- Do not introduce a distributed queue before the single-process design proves
  it needs one.

## Upload Input

V1 should accept split Incus VM image inputs:

- structured publish metadata
- an Incus metadata tarball
- a qcow2 root disk

The metadata tarball is the `incus.tar.xz` item referenced by simplestreams.
The root disk is emitted as `disk.qcow2` with simplestreams file type
`disk-kvm.img`, which makes Incus treat the image as a virtual-machine image.

Container image support can be added later by accepting the corresponding Incus
metadata tarball plus root filesystem artifact and emitting the appropriate
simplestreams file type.

## Publish Metadata

The upload API uses a product-owned metadata contract. This is not the
simplestreams schema; it is the clean input model from which `imgsrv` generates
simplestreams.

```json
{
  "name": "ubuntu-base",
  "version": "2026.04.30-1",
  "architecture": "x86_64",
  "variant": "default",
  "os": "Ubuntu",
  "release": "noble",
  "release_title": "Noble",
  "description": "Ubuntu Noble base VM image",
  "aliases": ["ubuntu-base/stable"]
}
```

Required identity fields:

- `name`
- `version`
- `architecture`
- `variant`

The tuple `(name, version, architecture, variant)` is immutable once published.
Uploading the same tuple with different content returns `409 Conflict`.
Uploading the same tuple with the same content should be idempotent and return
the existing image/job record.

`architecture` is accepted in operator-facing terms, such as `x86_64`, and is
normalized when emitting simplestreams, such as `amd64`.

`version` is the publisher-facing version string. `imgsrv` derives a
simplestreams-compatible serial from it. The emitted serial must begin with
`YYYYMMDD`, because Incus parses the first eight characters as the image date.

Example:

```text
metadata.version = 2026.04.30-1
simplestreams serial = 20260430_1
```

Aliases are mutable convenience names. They must not be used where exact
reproducibility matters. The service should always add a version-specific alias
and may also attach caller-provided aliases to the selected current image.

```text
version alias = ubuntu-base/2026.04.30-1
mutable alias = ubuntu-base/stable
```

## Immutability

Published image versions are immutable. Mutable aliases are separate records
that point at published image versions.

Recommended catalog invariants:

- `(name, version, architecture, variant)` uniquely identifies one published
  image version.
- A published image version cannot be modified in place.
- CAS blobs cannot be overwritten.
- A mutable alias can move between image versions only through an explicit
  catalog update.
- API responses should make clear whether a reference is immutable or mutable.

Automation should pin the full Incus fingerprint or the version-specific alias.
Human workflows may use aliases such as `stable`.

## Simplestreams Projection

Incus reads a simplestreams remote by fetching JSON and then downloading the
paths referenced by that JSON. For `imgsrv`, the simplestreams root is the
service root.

```text
/streams/v1/index.json
/streams/v1/images.json
/cas/sha256/<first-two-hex>/<digest>
```

The first two paths are generated by `imgsrv`. CAS paths are immutable blobs.

### Product Strategy

Simplestreams aliases are product-level. To keep alias behavior obvious, v1
emits one simplestreams product per published immutable image version. Each
product has exactly one `versions` entry.

This avoids the confusing behavior where one product has many versions but the
product-level alias resolves only to Incus' preferred/latest version.

Derived values:

```text
imgsrv identity:
  name = ubuntu-base
  version = 2026.04.30-1
  architecture = x86_64
  variant = default

simplestreams:
  product_key = imgsrv:ubuntu-base:2026.04.30-1:amd64:default
  serial = 20260430_1
  aliases = ubuntu-base/2026.04.30-1,ubuntu-base/stable
```

Because the generated product has one version, aliases effectively point at
that exact published image. Moving aliases such as `stable` are represented by
changing which generated product receives that alias.

### Generated index.json

`index.json` is discovery. It points Incus at the product file and lists the
product keys currently available.

```json
{
  "format": "index:1.0",
  "index": {
    "images": {
      "datatype": "image-downloads",
      "path": "streams/v1/images.json",
      "format": "products:1.0",
      "products": [
        "imgsrv:ubuntu-base:2026.04.30-1:amd64:default"
      ]
    }
  }
}
```

### Generated images.json

`images.json` describes each Incus image and the files needed to download it.

```json
{
  "content_id": "imgsrv",
  "datatype": "image-downloads",
  "format": "products:1.0",
  "products": {
    "imgsrv:ubuntu-base:2026.04.30-1:amd64:default": {
      "aliases": "ubuntu-base/2026.04.30-1,ubuntu-base/stable",
      "arch": "amd64",
      "os": "Ubuntu",
      "release": "noble",
      "release_title": "Noble",
      "variant": "default",
      "versions": {
        "20260430_1": {
          "items": {
            "incus.tar.xz": {
              "ftype": "incus.tar.xz",
              "path": "cas/sha256/aa/aaa...",
              "sha256": "aaa...",
              "size": 12345,
              "combined_disk-kvm-img_sha256": "ccc..."
            },
            "disk.qcow2": {
              "ftype": "disk-kvm.img",
              "path": "cas/sha256/bb/bbb...",
              "sha256": "bbb...",
              "size": 987654321
            }
          }
        }
      }
    }
  }
}
```

The item paths are relative to the simplestreams root. If the Incus remote is
`https://images.example.com/`, then `cas/sha256/aa/aaa...` resolves to
`https://images.example.com/cas/sha256/aa/aaa...`.

For split VM images:

- `incus.tar.xz` is the Incus metadata tarball.
- `disk.qcow2` is the VM root disk.
- `disk.qcow2` uses `ftype: "disk-kvm.img"` so Incus treats it as a VM image.
- `combined_disk-kvm-img_sha256` is the full Incus fingerprint for metadata
  bytes followed by root disk bytes.

## What Incus Shows

`incus image list <remote>:` converts simplestreams products into normal Incus
image rows. The default columns are:

```text
ALIAS | FINGERPRINT | PUBLIC | DESCRIPTION | ARCHITECTURE | TYPE | SIZE | UPLOAD DATE
```

For the example above, the user should see something shaped like:

```text
ALIAS                             FINGERPRINT   PUBLIC  DESCRIPTION                         ARCHITECTURE  TYPE             SIZE       UPLOAD DATE
ubuntu-base/stable (1 more)       ccc...        yes     Ubuntu Noble amd64 (20260430_1)      x86_64        VIRTUAL-MACHINE  ...        2026/04/30
```

If the version-specific alias should be what users see first, do not attach a
shorter alias like `stable`; Incus' default alias column shows the shortest alias
plus a count of additional aliases.

## API Surface

The write API is authenticated and separate from the read projection.

```text
POST /api/images
GET  /api/images/{image_id}
GET  /api/jobs/{job_id}
```

`POST /api/images` accepts publish metadata plus image files and returns
`202 Accepted` after the upload is durably staged.

Example response:

```json
{
  "image_id": "img_01J...",
  "job_id": "job_01J...",
  "state": "received"
}
```

`GET /api/images/{image_id}` returns the logical image record, aliases, artifact
URLs, digests, Incus fingerprint, and the latest job state.

`GET /api/jobs/{job_id}` returns publication progress and failure details.

Suggested job states:

- `received`
- `validating`
- `packaging`
- `publishing`
- `published`
- `failed`

Only `published` records may appear in generated simplestreams responses.

## Processing Model

Publication runs out of band after upload.

The upload request should not stay open while validation, checksumming,
fingerprint calculation, CAS promotion, and database publication run. Those
operations are I/O-heavy and are easier to make resumable when represented as a
durable job.

Recommended v1 worker model:

- same Go binary
- in-process worker goroutine
- one active publication by default
- durable job table in PostgreSQL
- staged files on the same data volume
- startup recovery that resumes or fails stale `received`/`processing` jobs

Only introduce a separate worker service, Redis, NATS, or additional queueing
infrastructure after the single-process model shows real limits.

## Storage Layout

Use a layout that separates durable catalog state from local staging and
immutable blobs.

```text
PostgreSQL
  catalog and job state

/data/imgsrv/
  staging/
    jobs/<job_id>/

  cas/
    sha256/
      aa/
        aaa...
      bb/
        bbb...
```

CAS files are immutable. Dynamic endpoints are generated from committed catalog
records and point at CAS content.

All staging and CAS paths should live on the same mounted filesystem so the
service can use rename-based promotion where possible.

## Publication Invariant

Clients must never observe a half-published image.

The worker should:

1. Validate publish metadata and image files.
2. Write uploaded files under a staging path.
3. Compute artifact digests and the Incus image fingerprint.
4. Store finalized blobs in CAS.
5. Create or update image/job records in one PostgreSQL transaction.
6. Mark the image `published`.

If any step fails, keep the previous published catalog intact and mark the job
`failed` with enough detail for a publisher to retry or delete it.

The dynamic simplestreams endpoints should read from a consistent committed
catalog snapshot. Index responses should not include records whose blobs are not
already present in CAS.

## Serving And Caching

Index paths should be cacheable only briefly:

```text
/streams/v1/index.json
/streams/v1/images.json
```

CAS blob paths are immutable and can use long cache lifetimes:

```text
/cas/sha256/...
```

The Incus remote URL must use HTTPS with a certificate trusted by Incus clients.

## Security

V1 should keep security boring:

- authenticate write APIs with a strong bearer token or mTLS
- keep read paths private unless there is a reason to expose them
- do not allow caller-selected output paths
- validate upload size and format before processing
- record source digests and derived artifact digests
- keep deletion/manual repair as authenticated administrative actions

## Prototype Plan

Build the smallest vertical slice before adding policy or cleanup features.

1. Accept one split VM image upload: publish metadata, `incus.tar.xz`, and
   `disk.qcow2`.
2. Persist the upload and create a PostgreSQL job record.
3. Run one in-process worker that:
   - validates required metadata
   - computes metadata and disk digests
   - computes the combined Incus fingerprint
   - stores blobs in CAS
   - publishes the image record in PostgreSQL
4. Generate `index.json` and `images.json` dynamically from the PostgreSQL
   catalog.
5. Put a reverse proxy in front of CAS paths.
6. Validate with:
   - `incus remote add ... --protocol=simplestreams`
   - `incus image list` against the new remote
   - `incus launch` or `incus image copy` by version-specific alias

## Open Questions

- Should the Incus remote root be the site root or a path prefix?
- Should v1 accept only split VM image uploads, or also Incus unified tarballs?
- Should moving aliases like `stable` be accepted in upload metadata, or managed
  by a separate alias update endpoint?
- Should the service generate basic Incus metadata when a publisher supplies
  only a qcow2 disk plus publish metadata?
- What retention policy is acceptable once image versions accumulate?
