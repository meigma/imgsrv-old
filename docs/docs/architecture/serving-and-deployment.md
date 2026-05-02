---
title: Serving And Deployment Architecture
description: The runtime split between imgsvr, the reverse proxy, HTTPS, routing, and cache behavior.
---

# Serving And Deployment Architecture

The default v1 deployment unit is a single Go service and one data volume.
`imgsvr` serves the write API, generated simplestreams metadata, and CAS blobs
directly. CAS storage is exposed through an internal store contract and defaults
to imgsrv's local filesystem adapter under the data volume. A reverse proxy is
recommended for production TLS and routing, but it is not required for the core
CAS serving contract.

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

reverse proxy
    |
    +-- /api/...                     -> imgsvr
    +-- /streams/v1/index.json       -> imgsvr
    +-- /streams/v1/images.json      -> imgsvr
    +-- /cas/sha256/...              -> imgsvr or static CAS files
```

This shape keeps small deployments simple while leaving room for production
infrastructure to take over TLS, routing, and blob serving.

The default local adapter is intentionally separate from Go CDK `fileblob`.
`fileblob` remains available for explicit Go CDK blob URLs, but the default
runtime path needs same-filesystem promotion, fsync of file and directory state,
and `*os.File` readers so `net/http` can preserve sendfile-style serving for
large image blobs.

## Go Service Responsibilities

The Go service owns:

- upload API handling
- authentication for write APIs
- publish metadata and format validation
- optional materialization generation
- publication job state
- CAS promotion
- catalog mutation
- generated simplestreams metadata
- CAS blob serving

The service is the only component that mutates catalog state. It is also the
only component that decides when an image is published.

Direct CAS serving must stay narrow: sharded digest-addressed paths only, no
directory listing, no caller-selected paths, and response behavior compatible
with Incus image downloads. When practical, direct serving should include
content length, range support, and long immutable cache headers.

Direct CAS serving should be configurable. Deployments that serve immutable CAS
files directly from a reverse proxy can disable `imgsvr`'s static CAS handler so
there is only one serving path for blob content.

## Reverse Proxy Responsibilities

The reverse proxy can own:

- TLS termination
- trusted HTTPS endpoint for Incus clients
- route dispatch between API, generated metadata, and CAS blobs
- large static downloads
- range requests
- access logs
- cache headers for static CAS responses

The reverse proxy does not make publication decisions and does not mutate
catalog state.

A reverse proxy may either proxy CAS requests to `imgsvr` or serve immutable CAS
files directly when deployed with access to the CAS backend. Direct proxy/static
serving must preserve the same path, caching, and visibility semantics as
`imgsvr`'s CAS handler.

## Routing

The serving model separates mutable dynamic responses from immutable blobs:

```text
/api/...                     -> imgsvr
/streams/v1/index.json       -> imgsvr
/streams/v1/images.json      -> imgsvr
/cas/sha256/...              -> imgsvr or static CAS files
```

The generated simplestreams paths and CAS paths must resolve under the same
remote root from Incus' point of view.

The v1 remote lives at the site root. A remote such as
`https://images.example.com/` serves generated metadata under
`/streams/v1/...` and immutable blobs under `/cas/...`. Path-prefix hosting is a
future deployment option, not part of the initial serving contract.

## Caching

Generated index paths are cacheable only briefly:

```text
/streams/v1/index.json
/streams/v1/images.json
```

They reflect mutable catalog state, especially alias movement and newly
published images.

CAS blob paths are immutable:

```text
/cas/sha256/...
```

They can use long cache lifetimes because a digest path never changes content.

## Access Model

Write APIs are authenticated. Read paths are network-private in v1 rather than
authenticated per request.

This keeps simplestreams consumption straightforward for Incus clients. The
first deployment should make the remote reachable only from trusted networks or
through the operator's private access layer. Per-request read authentication can
be added later if Incus clients can consume it cleanly and the deployment needs
that boundary.

The Incus remote URL must use HTTPS with a certificate trusted by Incus clients.
That requirement belongs to the serving architecture even if the exact
certificate management mechanism is deployment-specific.

## Scaling Boundary

V1 should not introduce a distributed queue, external database, or separate
worker service before the single-process design proves it needs one.

The initial serving architecture leaves room to move CAS serving, worker
execution, or storage behind stronger infrastructure later, but those are
evolution points rather than v1 requirements.

Splitting the API server and worker into separate processes should be driven by
implementation evidence, not by the first architecture draft. Evidence could
include the in-process worker harming publication reliability, API
responsiveness, deployability, or operational isolation. Until that pressure is
real, the single Go binary remains the architecture.

## Open Questions

No open questions remain for the v1 serving and deployment architecture.
