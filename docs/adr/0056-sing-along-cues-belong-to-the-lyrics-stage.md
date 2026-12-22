# ADR 0056 — Sing-along cues belong to the lyrics stage

Date: 2026-12-22
Status: accepted

## Context

KaraFun draws its own karaoke picture: each singer's lines in a color, two
singers' lines lit at the same time, and a bar during the intro and
interludes. OpenKara showed the same lyrics with one lit line at a time and
nothing in an interlude. The picture itself is a feature of the KaraFun
apps. The catalog gives sources only word timings and the singer of each line.

## Decision

Draw these cues in the OpenKara lyrics stage from timing data in TTML. Do not
copy or embed the KaraFun picture. Any TTML lyrics get the cues. LYS lyrics get all but
the singer cues, because they do not name singers. The audience window and
AirPlay get the cues from the same stage.

- `LyricLine.EndMS` keeps the end of a line. Every line that is being sung is
  active. Lines that overlap for at least half of the shorter one scroll as one.
- In a duet, each of the two singers has a color. Left-aligned lyrics also put
  the second singer on the right. A song with one singer keeps the theme color.
- Five seconds or more without singing show a bar that fills until the next line.
- The seek bar of a duet shows when each singer sings.

## Consequences

- LRC gives no line ends. It shows a bar only in the intro and at blank lines.
- Sources need no display code and no protocol change.
- The audience window sweeps the words like the main window.
