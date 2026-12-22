# ADR 0055 — Start online songs with the lead vocal muted

Date: 2026-12-21
Status: accepted

## Context

A source can supply the lead vocal as its own stem
([ADR 0051](0051-stream-multitrack-preview-stems-from-chunked-containers.md)).
Every stem started at full level, so a singer had to mute the original singer
at the start of each song. Karaoke apps start with the lead vocal off.

A duet has one lead vocal stem per singer. A singer often keeps one of them on
to sing the other part, which says nothing about the next song.

## Decision

Lead vocal stems start muted. When a song has one lead vocal stem, its level
and mute state carry to the next online song until the app quits. Changes to
the stems of a duet apply to that song only. The mix applies before the first
audio frame, because a fade from full level lets the vocal through.

## Consequences

- Backing vocals and accompaniment still start at full level.
- Library songs keep their own stem mix. This decision does not change them.
- The setting is not saved, so a new session starts with the vocal muted.
