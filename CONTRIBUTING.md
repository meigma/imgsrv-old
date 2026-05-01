# Contributing

Thank you for your interest in contributing to `imgsrv`.

This guide covers questions, bug reports, feature requests, and pull requests.
For private vulnerability reporting, use [SECURITY.md](SECURITY.md) instead of
public channels.

## Asking Questions

Use [GitHub Discussions](https://github.com/meigma/imgsrv/discussions) for usage
questions, troubleshooting, and general discussion.

## Reporting Bugs

Report non-security bugs through
[GitHub Issues](https://github.com/meigma/imgsrv/issues).

Include the following details when possible:

- version, commit, or environment details
- steps to reproduce
- expected behavior
- actual behavior
- logs, screenshots, or a minimal reproduction

If you are reporting a security issue, stop and follow [SECURITY.md](SECURITY.md)
instead.

## Proposing Features

Use [GitHub Issues](https://github.com/meigma/imgsrv/issues) for feature
requests and design proposals. For larger changes, describe the problem, the
proposed approach, and any compatibility or migration concerns before starting
implementation.

## Pull Requests

Contributors should:

1. Keep changes focused and scoped to a single problem.
2. Add or update tests when behavior changes.
3. Update documentation when user-facing behavior changes.
4. Describe the change clearly in the pull request.
5. Make sure CI passes before requesting review.

## Local Setup

Install documentation dependencies:

```sh
cd docs
npm ci
```

Run the documentation site locally:

```sh
cd docs
npm run start
```

Run the repository CI contract before opening a pull request:

```sh
moon ci --summary minimal
```

## License

This repository is dual-licensed under Apache-2.0 and MIT. See
[README.md](README.md#license).
