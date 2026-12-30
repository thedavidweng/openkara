# ADR 0065 — Choose lyrics by timing level and keep every result

Date: 2026-12-29
Status: accepted; supersedes 0026 and 0027, amends 0049

## Context

ADR 0026 took the first source in a fixed order that had timed lyrics. ADR 0027
let only AMLL replace Line-timed Lyrics. ADR 0049 added the Streaming Source.
LRCLIB now supplies word timing in its Lyricsfile format, and Musixmatch
supplies word timing to users who have an API key. With a fixed order, a
Line-timed result from an early source hides a Word-timed result from a later
one. The library also kept only one result, so a replacement lost the lyrics
that it replaced. That loss is why ADR 0027 protected embedded and sidecar
lyrics from an upgrade.

## Decision

Compare the results of all enabled sources. Word-timed Lyrics win over
Line-timed Lyrics, and Line-timed Lyrics win over plain text. The user sets the
order of the Online Lyrics Sources and can turn each one off. That order decides
only between results with the same timing level. Local files are read first, show
at once, and win against an online result with the same level.

Store the result of each source in `lyrics_candidates`. The `lyrics` table still
holds the lyrics in use. An automatic lookup can replace the lyrics in use only
with a finer timing level. This now includes embedded and sidecar lyrics,
because the replaced lyrics stay available. An automatic lookup never replaces
manual lyrics or a source that the user chose (`lyrics.pinned`).

Convert Lyricsfile and Musixmatch word timing to TTML before storage. TTML keeps
the end times, and every version of OpenKara can read it. Use only the official
Musixmatch API with the key of the user. Keep the key in the credential store.

## Consequences

- A new source returns raw lyrics. It does not decide its own rank.
- A lookup waits a short time after the first usable result. The wait ends early
  when it has Word-timed Lyrics and no earlier source is still pending. If the
  best result is then not Word-timed Lyrics and a source is still pending, the
  background upgrade asks all sources again.
- A failed source prevents the 7-day probe stamp and the negative cache.
- A song with Line-timed embedded or sidecar lyrics now causes online requests,
  unless the user turns off the online sources.
- An error from Musixmatch must not contain the request URL, because the URL
  contains the key.
- Lyrics that OpenKara times itself can use one more candidate row.
