---
title: Serving And Deployment Architecture
description: The runtime split between imgsvr, edge infrastructure, HTTPS, routing, and cache behavior.
---

# Serving And Deployment Architecture

The default v1 deployment unit is a single Go service, PostgreSQL catalog
state, and one data volume for local byte storage. `imgsvr` serves the write
API, direct-download API, generated simplestreams metadata, and artifact bytes.
CAS storage is exposed through an internal store contract and defaults to
imgsrv's local filesystem adapter under the data volume.

An edge proxy may terminate TLS and route traffic, but it does not serve CAS
files as an equivalent product path. Artifact visibility and delivery policy
remain inside `imgsvr`.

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

edge proxy
    |
    +-- /api/...                     -> imgsvr
    +-- /streams/v1/index.json       -> imgsvr
    +-- /streams/v1/images.json      -> imgsvr
    +-- /cas/sha256/...              -> imgsvr
```

This shape keeps small deployments simple while leaving room for production
infrastructure to take over TLS and routing.

The default local adapter is intentionally separate from Go CDK `fileblob`.
`fileblob` remains available for explicit Go CDK blob URLs, but the default
runtime path needs same-filesystem promotion, fsync of file and directory state,
and `*os.File` readers so `net/http` can preserve sendfile-style serving for
large image blobs.

## Go Service Responsibilities

The Go service owns:

- upload API handling
- durable upload session state
- upload reconciliation from finished transport uploads into working sources
- direct-download API handling
- authentication for write APIs
- accepted source artifact tracking
- publish metadata and format validation
- optional materialization generation
- generic job state and publication job details
- CAS promotion
- catalog mutation
- generated simplestreams metadata
- artifact byte delivery

The service is the only component that mutates catalog state. It is also the
only component that decides when an image is published. Upload backend finish
hooks can wake the service, but the service reconciler owns durable recovery and
job creation.

Download serving must stay narrow: semantic format download routes and
digest-addressed CAS paths only, no directory listing, no caller-selected paths,
and response behavior compatible with large image downloads. When practical,
direct serving should include content length, range support, and long immutable
cache headers for immutable bytes.

The semantic `/download` API is the durable client contract. It may stream bytes
with `200 OK` or return `307 Temporary Redirect` to a short-lived backend URL
after `imgsvr` enforces catalog visibility and access policy.

## Edge Proxy Responsibilities

The edge proxy can own:

- TLS termination
- trusted HTTPS endpoint for Incus clients
- route dispatch to `imgsvr`
- range requests
- access logs

The edge proxy does not make publication decisions, mutate catalog state, or
decide whether an artifact is visible.

The edge proxy should forward API, generated metadata, download, and CAS
requests to `imgsvr`. If an object-store deployment uses backend redirects, the
redirect target is produced by `imgsvr`; it is not a separately documented public
serving path.

## Routing

The serving model separates mutable dynamic responses from immutable blobs:

```text
/api/...                     -> imgsvr
/streams/v1/index.json       -> imgsvr
/streams/v1/images.json      -> imgsvr
/cas/sha256/...              -> imgsvr
```

The generated simplestreams paths and CAS paths must resolve under the same
remote root from Incus' point of view. Direct-download clients should use the
semantic API download routes rather than constructing CAS paths themselves.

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

V1 should not introduce a distributed queue, separate CAS-serving tier, or
separate worker service before the single-process design proves it needs one.

The initial serving architecture leaves room to move worker execution or storage
behind stronger infrastructure later, and object-store deployments may use
server-issued redirects. Those are backend delivery choices, not separate public
download APIs.

Splitting the API server and worker into separate processes should be driven by
implementation evidence, not by the first architecture draft. Evidence could
include the in-process worker harming publication reliability, API
responsiveness, deployability, or operational isolation. Until that pressure is
real, the single Go binary remains the architecture.
