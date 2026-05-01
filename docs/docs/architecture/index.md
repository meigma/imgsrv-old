---
title: Architecture
slug: /architecture
description: System architecture for imgsvr.
---

# Architecture

`imgsvr` is an Incus image publishing service. It accepts authenticated image
uploads from publishers, records immutable image versions, stores image artifacts
in content-addressed storage, and exposes a simplestreams-compatible read
interface that Incus clients can consume as a remote image server.

The service is deliberately narrow. It is not an OCI registry, an image builder,
or a general artifact store. V1 proves the smallest useful architecture for
publishing split Incus VM images and serving them through simplestreams.

## System Shape

The default v1 architecture is one Go service and one data volume:

```text
publisher/client
    |
    | POST /api/images
    v
imgsvr
    |
    | read/write
    v
data volume
    |
    +-- state/imgsvr.db
    +-- staging/jobs/...
    +-- cas/sha256/...

Incus client
    |
    | GET /streams/v1/index.json
    | GET /streams/v1/images.json
    | GET /cas/sha256/...
    v
imgsvr or reverse proxy
```

`imgsvr` owns the publication decision. It validates uploads, stages files,
computes digests and Incus fingerprints, promotes blobs into CAS, commits catalog
state, generates simplestreams metadata, and can serve CAS blobs directly.
The application CAS storage contract is `internal/cas.Store`; the default
deployment uses imgsrv's custom local filesystem adapter under the data volume.
Explicit `--cas-blob-url` deployments can opt into Go CDK blob backends, but
object-store support needs backend-specific integration tests before it is a
documented production commitment.

A reverse proxy is recommended for production TLS and routing. It may proxy CAS
requests to `imgsvr` or serve immutable CAS files directly when it has access to
the CAS backend. Direct CAS serving in `imgsvr` remains configurable so a
deployment can choose one blob-serving path.

## V1 Commitments

V1 accepts split VM inputs only: product metadata, an Incus metadata tarball, and
a qcow2 root disk. Publishers provide the Incus metadata tarball; `imgsvr` does
not generate metadata from a bare disk.

Published image versions are immutable. The tuple `(name, version, architecture,
variant)` identifies one image version and cannot be reused for different
content. Delete is a tombstone operation: deleted images disappear from
simplestreams metadata and their CAS content may be removed, but the catalog
record remains so immutable identities cannot be recreated with different bytes.

Aliases are mutable catalog records. Upload metadata may attach aliases as part
of publication, and alias movement should preserve enough history to explain
which immutable image version an alias moved from and to.

The simplestreams remote lives at the site root for v1. The generated
`index.json` and `images.json` responses include only published split VM images,
and CAS paths are immutable digest-addressed blobs.

The initial deployment keeps reads network-private rather than adding
per-request read authentication. Write APIs are authenticated. Separate worker
processes, external queues, external databases, automated retention, and broader
image-format support are future evolution points, not v1 requirements.

## Document Map

- [Publishing Architecture](./publishing.md)
  describes the write API, accepted inputs, publication job model, metadata
  responsibility, idempotency, aliases, and security boundary.
- [Catalog And Storage Architecture](./catalog-and-storage.md)
  describes image identity, immutable catalog records, aliases, tombstone delete,
  SQLite state, staging, and CAS layout.
- [Simplestreams Projection Architecture](./simplestreams-projection.md)
  describes how committed catalog state becomes simplestreams `index.json`,
  `images.json`, product keys, serials, aliases, and Incus-visible behavior.
- [Serving And Deployment Architecture](./serving-and-deployment.md)
  describes the runtime split between `imgsvr`, the optional reverse proxy,
  routing, HTTPS, direct CAS serving, caching, and the scaling boundary.
- [Lifecycle Architecture](./lifecycle.md)
  describes publication lifecycle state, restart recovery, failed jobs,
  authenticated delete, retention posture, and planned evolution.
