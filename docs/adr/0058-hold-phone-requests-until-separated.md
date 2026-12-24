# ADR 0058 — Hold phone requests until they are separated

Date: 2026-12-23
Status: accepted; who may search online sources is superseded by [0059](./0059-host-chooses-what-guests-may-use.md)

## Context

A phone can request a song that has no stems, or one that is only at an online
source. Queued at once, it may come up before it can be sung without its lead
vocal. Online requests also act with the host's accounts: they download files
into the library and spend the host's bandwidth and disk.

## Decision

- A requested library or imported song without stems is held and separated
  before it joins the queue. The host can turn this off. A failed separation
  still queues the song: singing over the original beats losing the request.
- Trusted phones and Full Control guests may search online sources and request
  their tracks. Requests Only guests stay limited to the local library, so they
  cannot make the host's account download anything.
- A source without the `import` capability streams only. Its tracks are never
  imported or separated, for the reasons in
  [0057](./0057-keep-offline-songs-under-the-terms-of-the-service.md), and join
  the queue as streaming entries.

## Consequences

- Imports and separations for phones run one at a time, so a song can wait for
  the ones requested before it.
- A held request is not in the queue, so phones list it apart. Requests are kept
  in memory and are lost when the app quits.
