# ADR 0059 — The host chooses what guests may use

Date: 2026-12-23
Status: accepted

## Context

[0058](./0058-hold-phone-requests-until-separated.md) tied online sources to
Full Control. A host who wanted guests to search one source also had to let them
skip songs and reorder the queue. Guests could not paste a YouTube link or sing
through their phones at all.

## Decision

- The host opens each place guests can request songs from on its own: the
  library, YouTube links, and every online source. Only the library is open by
  default, because the others act with the host's accounts, bandwidth, and disk.
  Full Control now covers playback and the queue only.
- Guests do not see the playlists of the host's own account, nor playlists a
  source does not label.
- The guest microphone is off, asks the host for each phone, or is allowed for
  everyone. It asks by default. An answer lasts for the guest session.
- The guest link stays on plain HTTP. Browsers only give a microphone to a
  secure page, so a guest who wants to sing opens the HTTPS page and accepts the
  self-signed certificate there. Guests who only request songs never see that
  warning.

## Consequences

- Guests with Full Control lose online sources until the host opens them.
- A source added later is closed to guests until the host opens it.
- This replaces the decision in 0058 about who may search online sources.
