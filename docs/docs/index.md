---
title: imgsrv Docs
slug: /
description: Documentation for imgsrv, an Incus image publishing service.
---

# imgsrv Docs

`imgsrv` is an Incus image publishing service for operating a private
simplestreams-compatible image server.

The project is in early implementation. The initial service goal is to accept
authenticated image uploads, publish immutable release versions and concrete
image variants, store image formats in a content-addressed store, and expose
optional simplestreams metadata that Incus can consume as a remote image source.

## Current Status

- Product shape is documented in the architecture guide.
- The repository contains CI, docs, repository-management scaffolding, and the
  first service packages.

## References

- [Repository](https://github.com/meigma/imgsrv)
- [Architecture guide](./architecture/)
- [Historical design draft](https://github.com/meigma/imgsrv/blob/master/DESIGN.md)
- [Contributing](https://github.com/meigma/imgsrv/blob/master/CONTRIBUTING.md)
- [Security policy](https://github.com/meigma/imgsrv/blob/master/SECURITY.md)

## Local Documentation

Run the docs site locally:

```sh
cd docs
npm ci
npm run start
```
