---
title: Direct Download Architecture
description: How clients resolve published image formats and retrieve artifact bytes through imgsvr.
---

# Direct Download Architecture

Direct downloads are the generic read path for stored image formats. They are
separate from Incus/simple-streams projection: a format can be directly
downloadable without being materialized for Incus.

`imgsvr` remains the policy boundary for downloads. Clients do not fetch
authoritative artifacts by reading the CAS backend directly, even when the CAS
backend is local disk or object storage.

## Lookup Model

The direct-download API follows the catalog stack:

```text
release -> version or alias -> image variant -> format -> download
```

The canonical lookup paths are:

```text
GET /api/images/{release}/{version-or-alias}/{os}/{architecture}/{variant}
GET /api/images/{release}/{version-or-alias}/{os}/{architecture}/{variant}/formats
GET /api/images/{release}/{version-or-alias}/{os}/{architecture}/{variant}/formats/{format}
GET /api/images/{release}/{version-or-alias}/{os}/{architecture}/{variant}/formats/{format}/download
```

The `{version-or-alias}` segment accepts either an immutable release version or a
release-scoped alias. Responses must make alias resolution explicit. If the
request used a mutable alias such as `stable`, the response includes the
resolved immutable release version so clients can pin it on future requests.

The route names intentionally avoid exposing `variants` as a required nested
collection segment. The `(os, architecture, variant)` tuple is already the image
variant identity under the selected release version or alias.

## Format Metadata

The format lookup response describes the stored artifact and links to the stable
download endpoint. Conceptually:

```json
{
  "release": "ubuntu-base",
  "requested_ref": "stable",
  "resolved_version": "2026.04.30-1",
  "resolved_by_alias": true,
  "variant": {
    "os": "ubuntu",
    "architecture": "x86_64",
    "variant": "default"
  },
  "format": "qcow2",
  "size_bytes": 1234567890,
  "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "cas_path": "cas/sha256/aa/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "download_url": "/api/images/ubuntu-base/2026.04.30-1/ubuntu/x86_64/default/formats/qcow2/download"
}
```

`download_url` is the durable client-facing retrieval link. `cas_path` is
metadata for traceability, diagnostics, and generated projections; it is not the
primary user-facing download contract.

## Download Endpoint

The terminal `/download` endpoint begins artifact retrieval. It may use either
server streaming or a backend redirect:

```text
200 OK                 artifact bytes are streamed by imgsvr
307 Temporary Redirect short-lived backend URL in the Location header
```

Clients must support both responses. They should treat the original `/download`
URL as the durable artifact link and must not persist redirected backend URLs as
stable identifiers.

Server streaming is the simplest delivery mode for the default local CAS
adapter. Redirects are an optimization for object-store deployments where
`imgsvr` can issue a short-lived backend URL after enforcing catalog visibility,
authentication, and tombstone checks.

## Relationship To CAS Paths

CAS paths are immutable digest-addressed object paths:

```text
/cas/sha256/{prefix}/{digest}
```

They remain useful for generated materialization metadata and implementation
diagnostics, but application clients should discover artifacts through the image
and format API. This keeps future storage backend changes, redirect behavior,
authorization, and retention policy behind the service contract.

## Visibility Rules

Direct download responses come from committed catalog state.

A format is downloadable only when its release version, image variant, and format
record are active. Tombstoned release versions, variants, or formats must not
resolve to downloadable artifacts. Materialization tombstones do not remove the
underlying direct-download format unless the format itself is also tombstoned.
