---
title: Architecture
slug: /architecture
description: System architecture for imgsvr.
---

# Architecture

`imgsvr` is a disk image artifact server. It accepts authenticated image uploads
from publishers, tracks durable releases and immutable release versions, stores
concrete image formats in content-addressed storage, exposes direct download
APIs, and optionally materializes stored formats for consumers such as Incus.

The service is deliberately narrow. It is not an OCI registry or an image
builder. V1 proves the smallest useful architecture for publishing `qcow2`
formats, serving direct downloads through the application, and projecting
selected formats into Incus/simple-streams metadata.

## System Shape

The default v1 architecture is one Go service, PostgreSQL catalog state, and
one data volume for local byte storage:

```text
publisher/client
    |
    | POST /api/images
    v
imgsvr
    |-- read/write --> PostgreSQL catalog
    |
    +-- read/write --> data volume
                       |
                       +-- uploads/tus/...
                       +-- working/jobs/...
                       +-- cas/sha256/...

download client
    |
    | GET /api/images/.../formats/qcow2
    | GET /api/images/.../formats/qcow2/download
    v
imgsvr

Incus client
    |
    | GET /streams/v1/index.json
    | GET /streams/v1/images.json
    | GET /cas/sha256/...
    v
imgsvr
```

`imgsvr` owns the publication decision. It tracks durable upload sessions,
claims completed uploads into local working sources, computes format digests,
generates Incus metadata and fingerprints when requested, writes blobs to the
configured sink, commits catalog state, generates simplestreams metadata, and
serves artifact bytes through application-controlled download paths.
The application CAS storage contract is `internal/cas.Store`; the default
deployment uses imgsrv's custom local filesystem adapter under the data volume.
Explicit `--cas-blob-url` deployments can opt into Go CDK blob backends, but
object-store support needs backend-specific integration tests before it is a
documented production commitment.

An edge proxy may still terminate TLS and route traffic to `imgsvr`, but CAS
serving outside the application is not part of the product contract. Blob
visibility, authentication, redirect policy, range behavior, tombstones, and
backend adaptation stay behind the service.

## V1 Commitments

V1 accepts `qcow2` uploads only. Publishers provide structured metadata, and
`imgsvr` generates Incus metadata only when the publication requests an Incus
materialization.

The catalog model is a stack: a release is the long-lived image line, a release
version is an immutable logical version of that release, an image variant is the
`(os, architecture, variant)` logical identity, a format is a concrete
downloadable blob attached to a variant, and a materialization is an optional
consumer-specific projection of a stored format. A release version can have
multiple image variants. Delete is a tombstone operation: tombstoned release
versions or variants disappear from read projections, tombstoned formats stop
direct downloads, tombstoned materializations stop their consumer projection, and
catalog records remain so immutable identities cannot be recreated with
different bytes.

Aliases are release-scoped catalog records that target release versions. Upload
metadata may attach aliases as part of publication, and alias movement should
preserve enough history to explain which immutable release version an alias moved
from and to.

Direct downloads are served through semantic API routes that resolve release
versions, aliases, image variants, and stored formats before starting artifact
retrieval. The stable client contract is the `/download` endpoint; it may stream
bytes directly with `200 OK` or issue `307 Temporary Redirect` to a short-lived
backend URL.

The simplestreams remote lives at the site root for v1. The generated
`index.json` and `images.json` responses include only active Incus
materializations, and referenced CAS paths are immutable digest-addressed blobs.
Direct-download-only formats stay available through the API but do not appear in
the Incus projection.

The initial deployment keeps reads network-private rather than adding
per-request read authentication. Write APIs are authenticated. Separate worker
processes, external queues, automated retention, and broader image-format
support are future evolution points, not v1 requirements.

## Document Map

- [Publishing Architecture](./publishing.md)
  describes the write API, accepted inputs, generic job lookup surface,
  durable upload sessions, publication job details, metadata responsibility,
  idempotency, aliases, and security boundary.
- [Catalog And Storage Architecture](./catalog-and-storage.md)
  describes release identity, immutable release versions and variants, aliases,
  stored formats, materializations, tombstone delete, catalog state, upload
  scratch, working sources, and sink layout.
- [Direct Download Architecture](./direct-download.md)
  describes semantic image lookup, format metadata, download URLs, direct
  streaming, backend redirects, and the relationship between API downloads and
  CAS paths.
- [Simplestreams Projection Architecture](./simplestreams-projection.md)
  describes how committed catalog state becomes simplestreams `index.json`,
  `images.json`, product keys, serials, aliases, and Incus-visible behavior.
- [Serving And Deployment Architecture](./serving-and-deployment.md)
  describes the runtime split between `imgsvr`, optional edge infrastructure,
  routing, HTTPS, server-mediated downloads, caching, and the scaling boundary.
- [Lifecycle Architecture](./lifecycle.md)
  describes upload-session lifecycle, the upload reconciler, generic job
  lifecycle state, publication phases, restart recovery, failed jobs,
  authenticated delete, retention posture, and planned evolution.
