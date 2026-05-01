# imgsrv

`imgsrv` is an Incus image publishing service for operating a private
simplestreams-compatible image server. It is intended to accept authenticated
image uploads, record immutable image versions, store image artifacts in a
content-addressed store, and expose metadata that Incus can consume as a remote
image source.

Status: early design and repository scaffolding. The service implementation has
not landed yet; the current product direction is captured in [DESIGN.md](DESIGN.md).

## Repository Layout

- [DESIGN.md](DESIGN.md) — design draft for the initial service shape.
- [docs/](docs/) — Docusaurus source for <https://imgsrv.meigma.dev>.
- [scripts/configure_github_repo.py](scripts/configure_github_repo.py) —
  helper for applying [.github/repository-settings.toml](.github/repository-settings.toml).
- [.github/workflows/ci.yml](.github/workflows/ci.yml) — CI entry point.

## Local Development

Prerequisites:

- Node.js `22.22.2`, matching [.nvmrc](.nvmrc).
- `npm`.
- Moon, for repository-level task orchestration.

Install and run the documentation site locally:

```sh
cd docs
npm ci
npm run start
```

Build the documentation site:

```sh
cd docs
npm run build
```

Run the repository CI contract locally:

```sh
moon ci --summary minimal
```

## Documentation

- Project docs: <https://imgsrv.meigma.dev>
- Repository: <https://github.com/meigma/imgsrv>
- Design draft: [DESIGN.md](DESIGN.md)

## Support

Use [GitHub Discussions](https://github.com/meigma/imgsrv/discussions) for
questions and general discussion. Use
[GitHub Issues](https://github.com/meigma/imgsrv/issues) for non-security bug
reports and feature requests.

Do not report vulnerabilities in public channels. See [SECURITY.md](SECURITY.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for contribution guidelines, local setup
expectations, and pull request workflow.

## Security

See [SECURITY.md](SECURITY.md) for supported versions and the private
vulnerability reporting path.

## License

`imgsrv` is licensed under either of:

- [Apache License, Version 2.0](LICENSE-APACHE)
- [MIT License](LICENSE-MIT)

at your option.
