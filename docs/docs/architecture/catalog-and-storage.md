---
title: Catalog And Storage Architecture
description: The architecture for release identity, immutable catalog records, aliases, upload scratch, working sources, and CAS storage.
---

# Catalog And Storage Architecture

`imgsvr` owns a catalog of releases, release versions, image variants, directly
downloadable image formats, optional materializations, and a content-addressed
blob store for image files. The catalog is the authoritative logical view of
what has been published. The content-addressed store is the authoritative byte
storage for immutable format blobs and generated materialization blobs.

The two move together: published catalog records point at CAS blobs, and dynamic
simplestreams metadata is generated from committed catalog records.

## Catalog Model

The catalog is a stack:

```text
release -> release version -> image variant -> stored format -> materialization
```

A release is the long-lived image line, for example `k0s-base`. A release
version is an immutable logical version of that release. An image variant is the
logical image identity for one operating system, architecture, and variant.
Formats are concrete downloadable blobs attached to that logical identity.
Materializations are optional consumer-specific projections attached to stored
formats.

A concrete image variant is identified by:

```text
(release name, version, os, architecture, variant)
```

The release/version pair identifies the logical version. The full tuple
identifies the concrete published variant. Neither is a moving channel.

Recommended catalog invariants:

- `(release, version)` uniquely identifies one immutable release version.
- `(release version, os, architecture, variant)` uniquely identifies one
  published image variant.
- Published release versions, image variants, formats, and materializations
  cannot be modified in place.
- A tombstoned release version or variant cannot be recreated with different
  content.
- CAS blobs cannot be overwritten.
- A mutable alias can move between release versions only through an explicit
  catalog update.
- API responses distinguish immutable references from mutable aliases.

Direct download consumers should pin immutable format digests, immutable release
versions, or version-specific aliases. Incus consumers should pin the full Incus
fingerprint or a version-specific alias. Human workflows may use mutable aliases
such as `stable`.

## Aliases

Aliases are separate release-scoped records that point at release versions.

The service always creates a version-specific alias, such as:

```text
ubuntu-base/2026.04.30-1
```

The service may also attach caller-provided mutable aliases, such as:

```text
ubuntu-base/stable
```

Mutable aliases are convenience pointers. They must not be treated as stable
identifiers for reproducible automation.

Alias movement should preserve the current target and a minimal movement
history. The history does not need to become a full audit subsystem in v1, but
it should record enough context to explain that an alias moved from one immutable
release version to another. The simplestreams projection expands release-version
aliases onto each active concrete image variant.

## Catalog State

The catalog store persists durable catalog and job state. SQLite remains the
default local provider for now. PostgreSQL is available as the target durable
catalog provider, and experimental rqlite support follows the same repository
contract.
The store contains enough information to answer write-side API requests, resolve
direct-download lookups, generate simplestreams metadata, and recover incomplete
publication jobs after restart.

At minimum, the durable state needs to represent:

- upload sessions with upload backend identity, intake status, expiration, and
  claimed publication job linkage
- releases, release versions, image variants, and descriptive metadata
- image variant formats with source filenames, source digests, CAS blob digests,
  and visibility state
- optional materializations with generated blob references, consumer identifiers,
  fingerprints or equivalent external identifiers, and visibility state
- aliases and their current targets
- minimal alias movement history
- tombstone state for deleted release versions, image variants, formats, and
  materializations
- generic job state, progress, failure details, and workflow-specific
  publication details
- accepted publication source artifacts with typed source locations, source
  filenames, source digests, and sizes

The exact schema can evolve during implementation. The architectural requirement
is that generated read responses and direct-download lookups come from a
consistent committed catalog snapshot.

## Retention And Delete

V1 has no automated retention policy. Published release versions, image
variants, and CAS blobs remain until an authenticated administrative delete
requests removal.

Delete is a tombstone operation for the catalog record. Tombstoned release
versions hide all of their image variants; tombstoned variants hide the logical
image identity; tombstoned formats stop direct format downloads; tombstoned
Incus materializations stop appearing in generated simplestreams metadata. The
database records remain so original immutable identities cannot be deleted and
then recreated with different content.

CAS blob removal must preserve the catalog invariants. A blob can be removed only
when no non-tombstoned catalog record still references it.

## Default File-Backed Layout

The default local deployment separates durable state, upload scratch, working
sources, and immutable blobs on one data volume:

```text
/data/imgsvr/
  state/
    imgsvr.db

  uploads/
    tus/

  working/
    jobs/<job_id>/

  cas/
    sha256/
      aa/
        aaa...
      bb/
        bbb...
```

The upload directory is owned by the upload backend, such as `tusd` filestore.
The working directory is owned by imgsrv publication jobs. Completed uploads are
claimed into working sources before processing, and jobs read from working
sources rather than from upload backend files. Remote storage is the publication
sink, not the place where upload-session processing or source validation runs.

When resumable uploads are enabled, the upload and working directories must be
local filesystem paths with compatible move or hardlink semantics. The service
should fail startup if the configured local upload and working paths cannot
support the claim operation safely.

The application CAS storage contract is `internal/cas.Store`. The default
runtime adapter is imgsrv's local filesystem CAS at `cas/`, preserving durable
promotion and direct `*os.File` serving for large image downloads. Deployments
can opt into explicit Go CDK blob URLs without changing public CAS paths, but
each promised backend needs its own integration coverage.

## Content-Addressed Storage

CAS paths are derived from blob digests. They are immutable and safe to serve
with long cache lifetimes.

For v1, CAS stores:

- the uploaded `qcow2` format blob
- the generated Incus metadata tarball when an Incus materialization is requested

The catalog stores the digest, source digest, source filename, size, and CAS path
for each directly downloadable format. Incus materializations store the generated
metadata blob reference and simplestreams-specific fields separately. CAS
promotion happens before a record becomes visible in the published catalog.

Application clients should resolve and download formats through semantic API
routes. CAS paths are still recorded in catalog responses for traceability and
generated projections, but they are not the primary user-facing download
contract.

## Consistency Boundary

Clients must never observe a half-published image.

The upload reconciler first converges completed upload sessions into accepted
source artifacts in the working directory. The publication worker then reads
accepted source artifacts, validates files, computes format digests, generates
materialization blobs when requested, writes finalized blobs to the configured
remote sink, and then commits catalog and job state in one atomic store
operation. Generated read responses must not include records whose referenced
blobs are not already present in the sink.
