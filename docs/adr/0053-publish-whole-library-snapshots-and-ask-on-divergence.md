# ADR 0053 — Publish whole library snapshots and ask the user on divergence

Date: 2026-12-10
Status: superseded by [0064](./0064-merge-library-changes-by-item-and-keep-the-newest.md)

## Context

ADR 0011, 0018, 0040, 0042 and 0045 built a remote library from an outbox, a manifest, per-song rebases and a verified base database. The Go rewrite must keep a remote library on Dropbox, Google Drive, WebDAV, iCloud Drive and folders that another app syncs. The rebase engine was the largest and riskiest part of the remote code, and a wrong rebase base silently loses one device's edits. A general sync tool such as rclone does not give an in-app sign-in and folder choice: it adds about 14 MB, needs cgo and fixes its OAuth redirect. iCloud Drive can evict a file, and a read of an evicted file fails with EDEADLK unless the process asks macOS to materialize dataless files.

## Decision

The live SQLite database of every library stays in the app data folder. OpenKara publishes the whole database as one snapshot: it uploads new media first, writes the snapshot with `VACUUM INTO`, and replaces the remote snapshot with a conditional write on the last known revision. A per-library lock and a mutation counter make sure that a publish does not hide an edit that happened during the publish. When the remote revision moved and the library also has local changes, OpenKara does not merge. It shows "Choice needed" and the user keeps this device's library or uses the remote library. On macOS, OpenKara sets the process I/O policy that materializes dataless files at launch. The iCloud switch moves the library and the streaming-sources folder into iCloud Drive and back.

## Consequences

- ADR 0011, 0018, 0040, 0042 and 0045 are superseded. There is no outbox, no manifest and no rebase.
- Each provider implements one small store: get, put with a revision condition, and media files. Google Drive checks the head revision before the put, because its API has no conditional upload.
- Two devices that edit offline lose no data, but the user must choose one library. Do not add a silent merge.
- When a library is adopted from the remote, delete its `-wal` and `-shm` files before the new database is opened.
- Do not add rclone or another general sync engine unless it gives an in-app sign-in and folder choice.
