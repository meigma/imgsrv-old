---
title: Catalog And Storage Architecture
description: The architecture for release identity, immutable catalog records, aliases, staging, and CAS storage.
---

# Catalog And Storage Architecture

`imgsvr` owns a catalog of releases, release versions, image variants, directly
downloadable image formats, optional materializations, and a content-addressed
blob store for image files. The catalog is the authoritative logical view of
what has been published. The content-addressed store is the authoritative byte
storage for immutable format and generated materialization blobs.

The two move together: published catalog records point at CAS blobs, and dynamic
simplestreams metadata is generated from committed catalog records.

## Catalog Model

A release is the long-lived image line, for example `k0s-base`. A release
version is an immutable logical version of that release. An image variant is the
logical image identity for one operating system, architecture, and variant.
Formats are the concrete downloadable blobs attached to that logical identity.
Incus/simple-streams output is an optional materialization attached to a stored
format.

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

Direct download consumers should pin immutable format digests or version-specific
aliases. Incus consumers should pin the full Incus fingerprint or a
version-specific alias. Human workflows may use mutable aliases such as
`stable`.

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

## State Store

SQLite stores the durable catalog and job state for v1. It should contain enough
information to answer write-side API requests, generate simplestreams metadata,
and recover incomplete publication jobs after restart.

At minimum, the durable state needs to represent:

- releases, release versions, image variants, and descriptive metadata
- image variant formats with source filenames, source digests, CAS blob digests,
  and visibility state
- optional Incus materializations with generated metadata blob references,
  simplestreams identifiers, Incus fingerprints, and visibility state
- aliases and their current targets
- minimal alias movement history
- tombstone state for deleted release versions, image variants, formats, and
  materializations
- job state, progress, and failure details

The exact schema can evolve during implementation. The architectural requirement
is that generated read responses come from a consistent committed catalog
snapshot.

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

The default local deployment separates durable state, staging, and immutable
blobs on one data volume:

```text
/data/imgsvr/
  state/
    imgsvr.db

  staging/
    jobs/<job_id>/

  cas/
    sha256/
      aa/
        aaa...
      bb/
        bbb...
```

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

## Consistency Boundary

Clients must never observe a half-published image.

The worker first stages and validates files, computes format digests, generates
materialization blobs when requested, promotes finalized blobs into CAS, and then
commits catalog and job state in one SQLite transaction. Generated simplestreams
responses must not include records whose referenced blobs are not already
present in CAS.

## Open Questions

No open questions remain for the v1 catalog and storage architecture.
