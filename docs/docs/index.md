---
title: imgsrv Docs
slug: /
description: Documentation for imgsrv, an Incus image publishing service.
---

# imgsrv Docs

`imgsrv` is an Incus image publishing service for operating a private
simplestreams-compatible image server.

The project is in early design and repository scaffolding. The initial service
goal is to accept authenticated image uploads, publish immutable image versions,
store image artifacts in a content-addressed store, and expose simplestreams
metadata that Incus can consume as a remote image source.

## Current Status

- Product shape is documented in the design draft.
- The repository contains CI, docs, and repository-management scaffolding.
- Service implementation work has not landed yet.

## References

- [Repository](https://github.com/meigma/imgsrv)
- [Design draft](https://github.com/meigma/imgsrv/blob/master/DESIGN.md)
- [Contributing](https://github.com/meigma/imgsrv/blob/master/CONTRIBUTING.md)
- [Security policy](https://github.com/meigma/imgsrv/blob/master/SECURITY.md)

## Local Documentation

Run the docs site locally:

```sh
cd docs
npm ci
npm run start
```
