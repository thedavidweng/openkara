# ADR 0066 — Tag songs with every language they use

Date: 2026-12-29
Status: accepted

## Context

`songs.language` held one romanizer name that the user set by hand. Many songs
use more than one language. Word timing on the device needs a model for each
language, so OpenKara must know the languages before it downloads a model.

## Decision

Store the languages of a song in `song_languages`, one row for each origin and
language. The origins are the user, the Streaming Source, the file tag, and the
lyrics. A choice by the user replaces the other origins. Without a choice, the
song has the union of the other origins. `yue` or `nan` from one origin replaces
`zh` from another, because services and tags often say only "Chinese".

Find the languages of the lyrics on the device. Characters decide between
scripts. A statistical detector decides between languages that share the Latin
or Cyrillic script. It judges the full text first and then groups of lines, and
a group cannot add a language that is easily confused with the main one.

## Consequences

- Cantonese songs with lyrics in standard written Chinese look like Mandarin.
  Only the source, the tag, or the user can correct them.
- Languages that OpenKara finds are not a change by the user (ADR 0064). They do
  not start a publication, but a published snapshot contains them.
- `songs.language` stays for older versions. It holds the romanizer of the
  user's choice, or nothing when the choice needs more than one.
- The romanizer uses one script for each call. A song in several scripts is
  split into one call for each script.
- A song that was imported before its source reported languages gets them from
  the tag and the lyrics only.
