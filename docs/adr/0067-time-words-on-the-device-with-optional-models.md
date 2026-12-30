# ADR 0067 — Time words on the device with optional models

Date: 2026-12-29
Status: accepted

## Context

Many songs have only line-timed lyrics in every source. Forced alignment can
find the time of each word when the text is known. No single small model covers
all languages well, and the most accurate model for Chinese permits only
non-commercial use.

## Decision

The user starts word timing for one song in the lyrics source panel. Nothing
runs automatically. The result is one more lyrics source, `aligned`, with the
rules of ADR 0065. It ranks after all other sources of the same timing level.

The language tags of the song (ADR 0066) and the script of each line select the
model:

- TIFA 1.0 for Mandarin and Cantonese (81 MB, CC BY-NC-SA 4.0).
- ultrastar_pitch CTC v3 for lines in Latin script (122 MB, MIT).

A line in another language keeps its line timing. OpenKara downloads a model
only when a song needs it, and shows the size first. The weights are never part
of the app. The app pins the URL, the size, and the hash of each file. The
models run on the CPU, in the ONNX Runtime that separation uses.

Each line is aligned alone, in the audio near its timestamp. The input is the
separated vocals, or the full song when it is not separated. If the median line
does not fit the audio, the lyrics are for another song or version, and OpenKara
stores nothing. A single line that does not fit keeps its line timing.

## Consequences

- On test lines, 97% of Mandarin characters and 87% of English words start
  within 100 ms of the reference with separated vocals, and 92% and 85% without
  separation. Cantonese and other languages in Latin script are not measured.
- A wrong line timestamp of more than about half a second gives wrong words.
- Lyrics that mark the singers of a duet are not supported, because the stored
  result has no place for the singers.
- Japanese and Korean need a reading for each word or another model. They are
  not supported yet.
- A commercial edition cannot use the TIFA weights.
