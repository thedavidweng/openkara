# ADR 0060 — Offer lyrics styles that let singers read ahead

Date: 2026-12-23
Status: accepted

## Context

Timed lyrics had one style: a list that scrolls to the line being sung.
Karaoke machines and KaraFun hold the lines still, and singers who know them
expect that. MyGo Music has more styles, Flow, Steps, and Tilt, which bring
in each word as it is sung.

## Decision

Offer three styles in the lyrics toolbar and the audience window, saved as
`lyrics_style`:

- `scroll` is the list, and stays the default.
- `karaoke` holds up to two lines in each half of the stage. When the last
  line of one half starts, the other half shows the lines after it. Sung text
  changes color at a sharp edge. After a silence, a cue slides into the first
  word.
- `line` shows only the line being sung, large, and swells each word as it is
  sung, as Flow does. Unsung words and the next line stay visible.

Leave out Steps and Tilt: words that appear as they are sung cannot be read
ahead. Write the styles from what the other apps show, without their source.

## Consequences

- Both new styles are centered, so the alignment and follow buttons show only
  for `scroll`. The blur setting also applies only there.
- Lyrics without word times change color a line at a time.
- Lyrics without any times keep their pages in every style.
- AirPlay shows the style of the audience window.
