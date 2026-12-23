# ADR 0057 — Keep offline songs under the terms of the service

Date: 2026-12-22
Status: accepted

## Context

The KaraFun apps download songs so that a subscriber can sing without a
network. OpenKara could only stream them. An import into the library would
keep the songs after the subscription ends and copy them to a cloud library.
KaraFun does not allow either.

## Decision

Add an optional source capability, `offline`. The host downloads the songs and
applies the same terms as the service's own apps:

- The source reports how many songs the account can keep and until when. The
  host refuses more songs, and stops playing them at that time until the source
  confirms the account again. It does not check the end before a download: the
  service answers each request itself.
- Songs belong to one account. They do not play while it is signed out. When
  another account signs in, or the source is removed, the host deletes them.
- The host seals each file with AES-256-GCM. The key is in the system
  credential store.
- The host counts a play after the time the service asks for. It keeps the plays
  made without a network and reports them when the service can be reached.

Offline songs are not library songs. They never enter the library database, a
cloud library, or stem separation. They play through Online Preview, with the
downloaded container in place of the network stream.

## Consequences

- Each song downloads once, one at a time. Three failures in a row stop the run.
- If the key is lost, the downloads cannot be read. The host deletes them, and
  the user downloads them again.
- The host reads the end of the subscription from the system clock.
- A song that changes at the service keeps its old copy until the user
  removes the download.
