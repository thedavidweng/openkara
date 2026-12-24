# ADR 0061 — Add registries from GitHub and from this computer

Date: 2026-12-24
Status: accepted

## Context

ADR 0041 lets anyone publish a Source Registry, but the way there was long. An
author hosted a registry document, wrote the size and SHA-512 of each archive
into it, and gave listeners its full URL. During development nothing could be
installed at all: the host refused HTTP, and the environment variables that the
Rust host had for this were not carried over to Go.

Magpie and MyGo Music install a plugin from its GitHub repository or from a
folder. Both leave the plugin in its author's repository.

## Decision

A registry address can also be a GitHub repository, or a plain HTTP URL on this
computer.

A repository stands for `registry.json` in its latest release. The release
workflow of the source template writes that file next to the archive, so both
appear together and nobody copies a checksum.

A registry on this computer replaces the environment variables
`OPENKARA_DEV_TRUSTED_REGISTRY_ORIGINS` and `OPENKARA_DEV_OFFICIAL_REGISTRY_URL`
of ADR 0051. It needs no switch, because the listener has to type the address:
an `openkara://` link still accepts HTTPS only. It opens this computer to the
registry document and its archives. A source that comes from it runs in the same
sandbox as any other and cannot declare an origin on this computer.

The host does not install from a folder. A package that arrives through a
registry takes the same path during development and after release.

## Consequences

- An author shares `owner/name`, and tests a source in an unmodified OpenKara.
- Another program on this computer that listens on the typed port could serve a
  package. It still needs the listener to install it, and it gains nothing that
  it cannot already do.
