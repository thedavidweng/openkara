# ADR 0064 — Merge library changes by item and keep the newest

Date: 2026-12-28
Status: accepted

## Context

ADR 0053 publishes the whole library database as one snapshot. When two
devices changed the library, the user must keep one copy and lose every change
in the other, also when the changes do not touch the same song. A mobile
edition that can edit makes this usual. Whole-library "newest wins" loses the
same changes without a question. A merge by item needs a change time on each
item and a record of each deletion. Today only playlists have a change time.

## Decision

Keep the snapshot, its conditional write and the per-library lock of ADR 0053.
Replace the choice between two libraries with a merge in the shared `remote`
package, which every edition uses.

- An item is one song's details, one song's lyrics with their offset, one
  song's stem set, or one playlist with its name, songs and order.
- Each item records when the user last changed it. A deletion leaves a record
  with its time.
- When both devices changed the library, the merge keeps the newer version of
  each item. A deletion competes by time like any other change. A playlist is
  one item: the newer playlist replaces the older one completely.
- Deleting a song deletes its details, lyrics and stems together. The merge
  compares the deletion with the newest change to any of the three. If the
  deletion is newer, all three go, and playlists drop the song. If a change is
  newer, the song stays with all three.
- A device merges every remote revision that it did not write, also when it has
  no unpublished change, and publishes the result if it differs. Deletion
  records are merged like items.
- The device keeps a local copy of its database before a merge replaces
  anything.
- The merged library is published with the same conditional write. If the
  remote changed again, the merge runs again on the newer snapshot.
- Remote media of a deleted or replaced item stays for 30 days after the
  change. After that, a device may delete it if no item in the merged library
  uses it.

## Consequences

- This supersedes ADR 0053, including its rule against a silent merge.
- A wrong device clock can make an older change win. The local copy is the way
  back.
- Items from before this change have no change time. An item with a time wins
  over one without. If neither has a time and they differ, ask the user.
- Work that the app does by itself, such as a lyrics lookup or a waveform, must
  not count as a user change.
- Google Drive has no conditional update. Two devices can both pass the revision
  check, and the later upload then hides the changes of the other device. That
  device still has them, and its next sync puts them back, because it merges
  the revision it did not write. Until then other devices do not see them.
- A device that was offline for more than 30 days can bring back a song whose
  remote media is gone. It uploads the media again if it has it. If not, the
  song stays in the library and shows that its audio is missing.
- An older desktop version does not record change times, does not refuse a newer
  database, and sets the database version back when it opens one. Released
  versions cannot be fixed. The app must recognize a snapshot that an older
  version wrote and tell the user to update that device.
- The desktop edition ships the merge first. A mobile edition stays read-only
  for remote libraries until then.
