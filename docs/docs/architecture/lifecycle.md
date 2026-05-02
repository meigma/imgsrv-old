---
title: Lifecycle Architecture
description: The architecture for publication lifecycle, restart recovery, administrative boundaries, and planned evolution.
---

# Lifecycle Architecture

This document covers architecture-level lifecycle behavior for `imgsvr`: how an
image moves from upload to publication, how incomplete work is represented, and
where the v1 design intentionally stops.

It does not define day-2 operations, disaster recovery, or runbooks.

## Publication Lifecycle

A publication job moves through the generic durable job state machine before its
result becomes visible through direct downloads or materialization projections:

```text
queued -> running -> succeeded
    \        \-----> failed
     \------------> failed
```

Publication-specific progress is reported as phases:

```text
received -> validating -> packaging -> publishing -> published
```

The exact internal phase names can change if implementation proves a better
shape, but the architecture requires durable generic state for:

- upload session created or resumed
- upload completed into an accepted source artifact
- validation or processing in progress
- publication complete
- publication failed with useful failure detail

Only a `succeeded` publication job whose catalog transaction committed feeds
read projections and direct-download lookup.

## Upload Session Lifecycle

Resumable upload sessions are durable intake state, separate from publication
jobs. A session tracks the upload backend identity, publisher metadata, expected
format, current status, expiration, and the publication job created after the
completed upload is claimed.

The upload backend owns mutable upload bytes under the local upload directory.
imgsrv owns the working directory. Claiming a finished upload moves or links the
completed upload into the working directory, validates that local source, records
an accepted source artifact, and queues the publication job. The claim operation
must be idempotent so a tus finish hook, startup recovery, and periodic
reconciliation can all call it safely.

Conceptual upload-session states are:

- `uploading`
- `finished_unclaimed`
- `claiming`
- `claimed`
- `abandoned`

The implementation encodes this boundary as imgsrv-owned upload-session,
backend-reference, completed-upload, working-source, and accepted-source-artifact
types. Transport adapters such as multipart intake or future tusd integration
may produce completed uploads, but they do not write catalog jobs directly and
they do not expose backend-owned paths as durable publication state.

## Startup Recovery

The v1 worker runs in the same Go binary as the API server. Because publication
is I/O-heavy and may be interrupted, job state must be durable enough for startup
recovery.

On startup, the service should inspect incomplete upload sessions and incomplete
jobs. Finished-but-unclaimed uploads are claimed into working sources and queued
as publication jobs. Incomplete jobs are resumed or marked stale as failed. The
goal is architectural consistency: restart must not expose half-published images
or permanently hide the fact that a received upload did not finish.

Recovery uses the same source-of-truth boundaries as normal publication:

- upload sessions record mutable transport state and expiration
- accepted source artifacts carry the typed source locations needed for resume
- CAS files are immutable
- catalog visibility comes from committed SQLite records
- direct downloads include only active formats
- simplestreams output includes only active Incus materializations

## Upload Reconciler

The upload reconciler is the durable recovery component for resumable intake. It
runs on startup and periodically while the service is active. It scans durable
upload sessions, checks the local upload backend state, calls the same
claim-finished-upload path used by tus finish hooks, and expires uploads that
have not completed within policy.

Tus hooks are wake-up signals, not authority. If a hook is missed, fails, or
races another process, the reconciler must still converge the durable session to
either `claimed` with a queued publication job or `abandoned` with local upload
state cleaned according to policy.

## Failure Model

Publication failure is represented in job state, not by partially mutating the
published catalog.

If validation, checksumming, optional materialization generation, fingerprint
calculation, CAS promotion, or catalog publication fails, the job state moves to
`failed` and the previous published catalog remains valid. A failed job should
include enough detail for a publisher or administrator to decide whether to
retry, replace the input, or clean up staged state.

Upload intake failure is represented in upload-session state. Expired or
explicitly terminated upload sessions can be marked abandoned without creating a
publication job. A finished upload that cannot be claimed should remain visible
to reconciliation until it is either claimed or intentionally abandoned.

The design does not require a full operational playbook at this stage.

## Administrative Boundary

Administrative actions are authenticated. V1 requires only one administrative
lifecycle action beyond normal publication and lookup: delete.

The architecture-level boundary is:

- normal publishers can create image publication jobs
- read consumers can fetch generated metadata and blobs according to the serving
  access model
- administrative mutation is explicit and authenticated
- delete follows the catalog tombstone model

Delete hides a release version, image variant, format, or materialization from
the relevant read projection and may remove image content from CAS for storage
management, but the catalog record remains tombstoned. Tombstoning a release
version hides all of its concrete variants; tombstoning a variant hides only
that `(os, architecture, variant)` identity; tombstoning a format stops direct
downloads; tombstoning an Incus materialization removes only the Incus
projection. Immutable identities remain reserved and cannot be deleted and then
recreated with different content.

Manual repair is not part of the v1 architecture unless implementation evidence
shows it is required. If repair is added later, it must not bypass catalog and
CAS invariants.

## Retention

V1 has no automatic retention policy.

Release versions and image variants accumulate until an authenticated delete
tombstones the catalog record and removes image content when safe. The lifecycle
architecture does not define a separate retention model from the catalog and
storage architecture.

## Planned Evolution

The v1 architecture deliberately starts with:

- one Go binary
- an in-process worker
- an in-process upload reconciler
- one active publication by default
- SQLite state
- local accepted source artifacts and imgsrv's local filesystem CAS on one data
  volume by default
- server-mediated direct downloads, with optional backend redirects

Separate worker services, distributed queues, external databases, richer policy,
and broader image-format support are future evolution points. They should be
introduced after the small vertical slice proves where the real pressure is.

Moving beyond the single-process model should be driven by implementation
evidence. Examples include the in-process worker harming publication
reliability, API responsiveness, deployability, or operational isolation. Until
that pressure exists, the single Go binary remains the lifecycle architecture.
