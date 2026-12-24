# ADR 0060 — Offer lyrics styles that let singers read ahead

Date: 2026-12-23
Status: accepted

## Context

Timed lyrics had one style: a list that scrolls to the line being sung.
Karaoke machines and KaraFun hold the lines still, and singers who know them
expect that. MyGo Music has more styles, Flow, Steps, and Tilt, which bring
in each word as it is sung.

A venue often has two displays. The audience watches one, and singers read the
other, or their phone.

## Decision

Offer three styles for the main window in the lyrics toolbar, saved as
`lyrics_style`:

- `scroll` is the list, and stays the default.
- `karaoke` holds up to two lines in each half of the stage. When the last
  line of one half starts, the other half shows the lines after it. Sung text
  changes color at a sharp edge. After a silence, a cue slides into the first
  word.
- `line` shows only the line being sung, large, and swells each word as it is
  sung, as Flow does. Unsung words and the next line stay visible.

The audience display, a window or AirPlay, has a style of its own, saved as
`audience_lyrics_style`. By default it follows the main window, as many people
sing from it. It adds one style:

- `video` is a lyric video. Each word comes in as it is sung, in one of four
  layouts, over the moving colors of the cover. A repeated line gets the same
  layout each time.

Do not offer `video` in the main window: words that appear as they are sung
cannot be read ahead. Write the styles from what the other apps show, without their source.

## Consequences

- Both new styles are centered, so the alignment and follow buttons show only
  for `scroll`. The blur setting also applies only there.
- Lyrics without word times change color a line at a time.
- Lyrics without any times keep their pages in every style.
- AirPlay shows the style of the audience display.
- `video` leaves out pronunciation, and shows background vocals only in lines
  that have nothing else.
- Everything `video` paints follows from the playback position, so a seek or
  AirPlay shows the same picture. Reduced motion keeps the words still.
