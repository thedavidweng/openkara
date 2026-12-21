# Contributing

Thanks for your interest in contributing.

## Getting Started

```bash
git clone https://github.com/thedavidweng/OpenKara.git
cd OpenKara
mise install   # install tools and hk Git hooks
```

The app downloads its separation model on first use. Node and pnpm are only
needed when working on `website/`; install those dependencies with
`pnpm install`.

## Development

```bash
go tool mygo dev       # run the desktop app
go tool mygo build     # build local app artifacts
node --run docs:dev    # website, after pnpm install
```

## Checks

The pre-push hook runs `mise run gate`: `gofmt`, `go vet ./...`, and
`go test -race -count=1 ./...`. Run it before opening a pull request. For
website changes also run `node --run docs:check` and `node --run docs:build`.

## Pull Requests

1. Fork the repository and create a feature branch.
2. Make your changes. Add tests when the change has behavior to pin.
3. Run the checks above for the areas you touched.
4. Open a pull request against `main`. Use Conventional Commits so release-please
   can generate the release notes.

## Commit Messages

This project follows [Conventional Commits](https://www.conventionalcommits.org/):

- `feat:` new feature
- `fix:` bug fix
- `docs:` documentation only
- `chore:` maintenance task
- `refactor:` a code change. It does not fix a bug or add a feature.
- `test:` add or update tests

## Releasing

Maintainers: see [docs/RELEASING.md](docs/RELEASING.md) for the release-please
process (merge the release PR; the Release workflow builds, verifies, publishes,
and submits the WinGet PR).

## License and CLA

The project is distributed under [AGPL-3.0-only](LICENSE). Before an external
contribution is merged, its contributor must sign [CLA version 1.0](https://github.com/thedavidweng/OpenKara/blob/cc7a3e1b7e24d9bbe10c2fc9f6b39ff84328d2f1/CLA.md).
The bot links the agreement and asks you to post this comment in the PR:

> I have read the CLA Document and I hereby sign the CLA

Use your own GitHub account. No external login, OAuth authorization, or
maintainer approval comment is required. A recorded signature is reused for
future contributions to this project under the same agreement version.
Comment `recheck` to refresh a check after correcting contributor identity.

A verified, maintainer-directed single-commit Google Stitch PR can receive a
PR-scoped advisory instead of a signature. The advisory does not write a
commit-wide CLA status or satisfy any required GitHub check. Before merging,
the maintainer revalidates the live PR, its head and the current exception
policy. Other contributions follow the normal signing workflow.

Contributors retain copyright. The CLA grants David Weng rights to distribute
accepted contributions under other open-source, commercial, and proprietary
terms, including closed-source paid or mobile editions. Users of an AGPL
release do not need to sign a CLA.

See [LICENSING.md](LICENSING.md) for historical grants and third-party licenses.

### Maintainer setup

Publish `cla-signatures` before publishing this workflow. This separate,
unprotected branch contains the versioned agreement and the signature JSON;
records start empty. For ordinary contributions, verify the **`CLA` commit
status** from GitHub Actions (app ID 15368) on the exact PR head. Do not use
`CLA Assistant` as the required check: comment-triggered runs belong to the
default branch.

The Stitch advisory is not a commit status or a required check. A maintainer
must revalidate the open PR, its exact head and target, the controlled App,
and the active policy before using the exception. Only a prior non-required
failure due to ordinary CLA signing is not applicable to that verified bot.
If the target requires the legacy `CLA` check, leave the bot PR unmerged
until the required check passes or an authorized policy change takes effect.

Each changed agreement version needs a new pinned document URL and a new
signature-file path. Do not treat existing version 1 signatures as consent to
a changed agreement. Historical contributions are not automatically signed.

The workflow never checks out or executes PR code. The upstream action is
pinned to Vapourfly's version 2.6.1, whose repository is now archived. It checks
at most 100 commits, reads the first page of PR comments, and does not parse
coauthor trailers. An external PR opener must also be a GitHub-linked commit
author; mismatched identity fails the check. Split larger PRs, sign before the
thread grows long, and
verify any additional coauthors' acceptance during the normal rights review.
A bot exemption is not evidence of ownership; third-party and employer rights
still need to be respected.
