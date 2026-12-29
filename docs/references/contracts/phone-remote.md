# Phone Remote Contract

Protocol changes must update this document before changing server, client, or UI code.

## Transport

- Trusted and guest phones share one server and one app backend.
- Each listener serves HTTPS and plain HTTP on the same port. A connection whose first byte is `0x16`, a TLS handshake record, is served over TLS; any other connection is served as plain HTTP. A connection that sends nothing within 5 seconds is closed.
- Guest routes answer over both. The guest link uses plain HTTP, so guests can request songs without a certificate warning. Only a guest's microphone needs a secure context: the guest page then moves to `https://<host>/guest/?tab=mic` on the same port, where the browser warns about the certificate and the cookie from plain HTTP stays valid. Guest tokens and cookies therefore cross the local network in clear text: someone sniffing the same Wi-Fi gains at most guest permissions, which anyone in the room gets by scanning the stage QR. Trusted routes require TLS because the trusted page can use the microphone at any time: a plain HTTP request to any other path is redirected with `308` to the same host and path over HTTPS.
- The server binds TCP4 listeners on the IPv4 loopback address and on each private or link-local IPv4 address of an active non-loopback interface. All listeners use the same port. Loopback is always bound.
- The default port is `38475`. If any listener cannot use that port, the server asks the operating system for a random free port and then binds every address to that port. It tries this fallback up to five times.
- TLS uses a self-signed ECDSA certificate. Trusted phones and guests who sing have to accept it. The certificate covers the loopback address, the `localhost` name, and each selected LAN IPv4 address. When the server starts, a stored certificate is reused only while it covers the current LAN addresses and is not within 30 days of expiry.
- TLS 1.2 is the minimum version. The server advertises HTTP/1.1 only.
- `allowedPeer` accepts loopback, private, and link-local unicast peers. Any other peer receives HTTP `403` before routing.
- Routed static and API responses carry these security headers:
  - `X-Content-Type-Options: nosniff`
  - `Referrer-Policy: no-referrer`
  - `Content-Security-Policy: default-src 'self'; img-src 'self' data: blob:; connect-src 'self' wss:; media-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`

## Pairings

There are two independent pairings on the same server. They have separate tokens, sessions, cookies, and state streams.

| Pairing | Path prefix | Cookie name | Cookie path | Pairing link |
| ------- | ----------- | ----------- | ----------- | ------------ |
| Trusted | `/` | `openkara_phone` | `/` | `https://<lan-ip>:<port>/#<token>` |
| Guest | `/guest/` | `openkara_guest` | `/guest/` | `http://<lan-ip>:<port>/guest/#<token>` |

The token is 32 lowercase hexadecimal characters. The embedded client reads it from the URL fragment and posts it to `api/pair` below the pairing root. A successful pairing response sets a session cookie with `HttpOnly` and `SameSite=Strict`, plus `Secure` when the pairing request came over TLS. A guest pairing over plain HTTP gets a cookie without `Secure`, which the browser would otherwise drop. The cookie has no explicit expiration. Sessions are server-side random values and are never persisted.

`POST api/pair` accepts one JSON object with either a token, `{"token":"<token>"}`, or a pairing code, `{"code":"1234"}`. Unknown fields, trailing JSON, a body over 16 KiB, a token longer than 128 bytes, both fields at once, a code that is not exactly four ASCII digits, or a code sent to the trusted root return `format`. A wrong or inactive token returns `token`. A successful response is HTTP `200` with `{"ok":true}` and sets the same cookie for both forms.

### Guest pairing code

- Codes pair guests only. The trusted pairing has no code.
- A guest pairing gets a four-digit code, drawn uniformly from `0000` to `9999` with a cryptographic random source, whenever its guest token is set. Ending the guest session clears the code.
- The code stays the same for the guest session. It changes only when the session ends, when a new session starts, or after a lockout below.
- A correct code creates a guest session exactly as the guest link's token does: same cookie, same `Secure` rule, same permission.
- A wrong code, or any code while no guest session is active, returns `403` with `wrongCode`.
- Wrong codes are counted across all clients, not per IP address. The fifth wrong code within 60 seconds of the first locks code pairing for 30 seconds and replaces the code at once, so the stage shows the new one. That request and every code request during the lockout return `429` with `tooManyTries` and a `Retry-After` header in whole seconds. A correct code resets the count.
- The embedded guest client asks for the code when it has no valid session, for example when opened from a home-screen icon or after the host ended the session.
- The code appears only in the desktop status the stage and Settings read. No phone API response or state snapshot contains it.

Rate limits are per remote IP address. Token pairing allows a burst of 5 attempts and refills at 0.2 attempts per second; code pairing uses the global limit above instead. Authenticated API routes allow a burst of 60 requests and refill at 30 requests per second.

### Error responses

JSON errors have the form `{"error":"<code>"}`. Some responses also include a short `message` string.

| Code | HTTP status | Meaning |
| ---- | ----------- | ------- |
| `token` | `401` | Missing or invalid session, wrong pairing token, or missing mutation header |
| `rate` | `429` | Rate limit exceeded |
| `format` | `400` | Malformed JSON, unknown fields, invalid identifiers, or values outside their ranges |
| `forbidden` | `403` | A valid guest session is not allowed to use this endpoint, action, or source |
| `youtubeLink` | `400` | Not a link to a single YouTube video |
| `wrongCode` | `403` | Wrong guest pairing code, or no guest session is active |
| `tooManyTries` | `429` | Code pairing is locked after too many wrong codes. `Retry-After` gives the wait in seconds |
| `song` | `404` | The requested `songId` is not in the local library |
| `source` | `404` | The online source is not usable: not enabled, not ready, without search, or signed out where it needs a sign-in. Also returned for YouTube while the host has it turned off |
| `unavailable` | `409` | The source refuses this track, the account cannot import or play it, or the YouTube video cannot be played |
| `requestsFull` | `409` | 20 requests are already being prepared |
| `queueEmpty` | `409` | `next` found no queued song after the current one. The client shows it as the last song |
| `noTrack` | `409` | A player action needs a loaded song and none is loaded |
| `action` | `500` or `502` | The server or app backend could not complete the requested action |

Unknown paths return HTTP `404`. Missing cover art also returns HTTP `404` without a JSON error.

## Endpoints and permissions

Paths in this table are relative to the pairing root. For example, the `GET /api/state` entry is `/api/state` under the trusted root and the same suffix under the guest root.

Every mutation, including `POST api/pair`, requires the header `X-OpenKara-Phone: 1`. If it is missing, the response is `401` with `token`. `POST api/pair` also requires a `Content-Type` media type of `application/json` and rejects requests with `Sec-Fetch-Site: cross-site` with `403` and `forbidden` before decoding JSON or accounting for wrong codes.

| Method | Path | Trusted | Guest, Requests Only | Guest, Full Control | Notes |
| ------ | ---- | ------- | -------------------- | ------------------- | ----- |
| GET | `/` or `/index.html` | yes | yes | yes | Embedded client HTML. No session required. |
| GET | `/app.css` | yes | yes | yes | Embedded client stylesheet. No session required. |
| GET | `/app.js` | yes | yes | yes | Embedded client script. No session required. |
| GET | `/worklet.js` | yes | yes | yes | Audio worklet. No session required. |
| GET | `/manifest.webmanifest` | yes | yes | yes | Web app manifest, `application/manifest+json`. `display` is `browser`, so a home-screen shortcut opens in the browser and keeps its pairing cookie. No session required. |
| GET | `/favicon-32.png`, `/apple-touch-icon.png`, `/icon-192.png`, `/icon-512.png` | yes | yes | yes | Favicon and home-screen icons, `image/png`, cacheable for a week. No session required. |
| GET | `/api/i18n` | yes | yes | yes | Client strings. No session required. Optional `lang` query. |
| POST | `/api/pair` | yes | yes | yes | Creates the pairing session named above. No prior session required. |
| GET | `/api/state` | yes | yes | yes | One state snapshot. |
| GET | `/api/events` | yes | yes | yes | Server-sent events carrying the same state snapshot. |
| GET | `/api/search` | yes | opened | opened | Needs `library` opened to guests. `q` is limited to 200 runes. At most 100 results. |
| GET | `/api/art/` | yes | yes | yes | Cover art. The song identifier follows this prefix and must be valid. |
| GET | `/api/sources` | yes | yes | yes | Where this phone may request songs from. |
| GET | `/api/sources/search` | yes | opened | opened | Search one online source. |
| GET | `/api/sources/playlists` | yes | opened | opened | Playlists of one online source. Guests do not get the host's personal ones. |
| GET | `/api/sources/playlist` | yes | opened | opened | Tracks of one playlist. |
| GET | `/api/youtube` | yes | opened | opened | The video a pasted link names. |
| GET | `/api/sources/art/` | yes | yes | yes | Cover of an online track, by the key the server handed out. |
| POST | `/api/request` | yes | opened, append only | opened | A library, online, or YouTube request. `playNext:true` needs Full Control. |
| POST | `/api/requests` | yes | no | yes | Dismiss a request that is being prepared. |
| POST | `/api/queue` | yes | no | limited | Guest decoded actions are limited to `play`, `remove`, and `move`. Those actions need Full Control. Other guest actions are always `forbidden`. |
| POST | `/api/player` | yes | no | limited | Guest decoded actions are limited to `toggle`, `next`, and `seek`. Those actions need Full Control. Other guest actions are always `forbidden`. |
| POST | `/api/lyrics/offset` | yes | no | no | Lyric offset stays trusted-only. |
| POST | `/api/mic/control` | yes | no | no | Microphone control stays trusted-only. |
| GET | `/api/mic` | yes | yes | yes | Whether this phone may use the microphone. |
| POST | `/api/mic/request` | no | yes | yes | Ask the host for the microphone. |
| GET | `/ws/mic` | yes | allowed | allowed | Microphone WebSocket. A guest needs the status `allowed`. |

"Opened" means the host opened that source to guests. Any other source returns `403` with `forbidden`. Opened sources and the microphone do not depend on Full Control.

### Mutation payloads

JSON mutation bodies are limited to 16 KiB. They must contain one object and unknown fields are rejected.

- `api/request`: either `songId`, or both `sourceId` and `trackId`. `singer` is optional display text limited to 64 runes, and `playNext` chooses insertion after the current song instead of appending. Song, queue, request, and source identifiers are 1 to 128 bytes using ASCII letters, digits, `-`, `_`, or `:`. A `trackId` belongs to the source and is opaque: 1 to 512 bytes of valid UTF-8 without control characters. Title, artist, and cover always come from the server's catalog. Unknown body fields are rejected.
- A successful `api/request` returns `{"ok":true,"preparing":<boolean>}`. `preparing` is `true` when the song is being prepared and is not in the queue yet.
- `api/requests`: `action` is `dismiss` and `id` is a request identifier. An unknown `id` succeeds, because the request may have just finished.
- `api/request` for a YouTube video uses `sourceId` `youtube` and the video identifier as `trackId`.
- `api/mic/request`: `name` is optional display text limited to 64 runes. The response is `{"status":"..."}`, as for `GET api/mic`.
- `api/queue`: `action` is `play`, `remove`, or `move`; `id` is required. `delta` is used by `move` and must be in `[-1000, 1000]`.
- `api/player`: trusted actions are `toggle`, `next`, `seek`, `volume`, `pitch`, `tempo`, and `stems`. `seek` requires `ms` up to 24 hours. `volume` requires `level` in `[0, 1]`. `pitch` requires `semitones` in `[-6, 6]`. `tempo` requires `rate` in `[0.5, 1.5]`. `stems` requires `vocals` and `accompaniment` in `[0, 1]`. The mixer actions `volume` and `stems`, and the pitch and tempo actions, stay trusted-only for guests in both permission modes.
- `api/lyrics/offset`: `songId` may be empty for the current song, `deltaMs` must be in `[-10000, 10000]`, and `reset` writes an offset of zero.
- `api/mic/control`: optional fields are `gain`, `reverb`, and `popFilter`. `gain` must be in `[0, 4]` and `reverb` in `[0, 1]`.

## Online sources

`GET api/sources` returns `{"library":true,"youtube":true,"sources":[{"id":"...","name":"..."}]}`. `library` and `youtube` tell whether this phone may request library songs and YouTube links. A guest gets only the sources the host opened. A source is listed when it is enabled and ready, declares `search`, and has a signed-in, unexpired session if search requires sign-in. These are the rules of the desktop source browser.

`GET api/sources/search?source=&q=&cursor=` returns `{"tracks":[...],"nextCursor":"..."}`. `source` is a source identifier, `q` is 1 to 200 runes, and `cursor` is empty or the previous `nextCursor`, at most 4096 bytes of valid UTF-8 without control characters. `nextCursor` is omitted on the last page.

`GET api/sources/playlists?source=&cursor=` returns `{"playlists":[{"id":"...","name":"...","section":"...","cover":"..."}],"nextCursor":"..."}` for a source that allows `playlists`. `section` is the source's own grouping and is omitted when unknown. A guest does not get playlists whose section is `personal` or unknown, because they belong to the host's account.

`GET api/sources/playlist?source=&id=&cursor=` returns the tracks of one playlist in the shape of a search, for a source that allows `playlist_tracks`.

`GET api/youtube?url=` returns `{"tracks":[...]}` with the single video the link names. Playlist links return `youtubeLink`. YouTube has no search. A requested video joins the queue at once and plays from YouTube, as on the desktop.

| Field | Type | Notes |
| ----- | ---- | ----- |
| `id` | string | Track identifier at the source, the `trackId` of a request |
| `title`, `artist` | string | |
| `album` | string | Empty when unknown |
| `durationMs` | number | Zero when unknown |
| `cover` | string | Path below the server. Omitted without a cover |
| `librarySongId` | string | Set when the track is already in the library |
| `available` | boolean | Whether this track can be requested |

`GET api/sources/art/<key>` serves a cover. The key is 64 lowercase hexadecimal characters naming an image the catalog registered. The server never fetches a URL from a phone. Anything that is not an image is `404`. Caching and `Content-Type` follow `api/art/`.

## Guest microphone

The host chooses one mode for all guests: `off`, `ask`, or `allow`. `GET api/mic` returns `{"status":"..."}` for the asking phone: `off`, `ask` (may ask the host), `waiting`, `allowed`, or `denied`. A denied guest may ask again. A trusted phone is always `allowed`.

In `ask` mode, `api/mic/request` shows the host a card with Allow and Don't Allow. The answer holds for that guest session until the host ends the guest session or changes the mode. At most 20 guests can wait at once.

Four phones, trusted and guest together, can sing at once, beside the computer's own microphone. One more receives `busy`. A phone's microphone lasts as long as its socket: it opens when the socket is ready and closes with it. The socket closes when the host withdraws the permission, with `off` when the host turns the microphones off, or after 5 seconds without sound data. Each voice has its own jitter margin and its own howl protection; reverb is shared.

The `hello` message is `{"type": "hello", "version": 1, "sampleRate": 48000, "name": "Alex"}`. The optional `name`, at most 64 characters, labels the phone's volume slider on the desktop; without one the slider shows the phone's number. The host sets each phone's level from 0 to 200% of the shared mic level. A session keeps its level until OpenKara quits, so a phone that reconnects sounds the same.

Microphone sound that arrives late is dropped, never queued: the phone stops sending while more than about 40 ms waits in its socket, and the desktop skips anything beyond its jitter margin. The margin starts at 6 ms, grows to at most 60 ms after dropouts, and shrinks again within seconds.

Browsers' echo cancellation stays off: it is made for calls, knows nothing of what the computer plays, and damages singing. Instead the desktop turns any microphone down while its voice, reverb included, stays above -12 dBFS for 100 ms, which ends a howl, and gives the level back at 0.5 dB per second. Music from the speaker that reaches the microphone is not removed.

On a Mac, AirDrop and Continuity make the Wi-Fi radio leave the access point's channel for up to about 90 ms, twice a second. No buffer hides that without the same delay. A wired connection avoids it, and so does an access point on the 5 GHz channel the Mac hops to, 149 in many regions.

## Requests

A request for a `songId`, or for an online track that is already in the library, is a library request. Any other online track follows the source:

- A source that declares `import` imports the track into the library, then separates and queues it. An import conflict is answered with keep: a phone never overwrites a library file.
- A source without `import` is never imported or separated. The track joins the queue at once as a streaming entry, as on the desktop.

With `phone_separate_requests` on, a library or imported song that can be separated, has no stems, and is not already queued is held until its separation ends. A failed or unavailable separation still queues the song. Turning the setting off queues every song held for separation.

The server runs one phone import and one phone-started separation at a time, first come first served, and joins a separation of the same song that is already running. A request for a song or track that is already being prepared succeeds without adding another. At most 20 requests exist at once. A request that can be queued at once never appears in `requests`.

Dismissing a request cancels its download. It does not cancel a separation. A dismissed request is never queued. A failed request stays until it is dismissed, or for 15 seconds. Requests live with the app: they continue when phones disconnect and when the server rebinds.

## Live permission changes

Guest permission is checked at the point of use, not only when headers are first accepted. After decoding a guest mutation, the server calls `authorizeAction`, which re-checks the session and the current permission before calling the app backend. If the host downgrades Full Control to Requests Only while a write is pending, a pending action that needs Full Control returns `403` with `forbidden` and does not reach the backend. An append request with `playNext:false` stays allowed after the downgrade. A source the host has just closed returns `403` with `forbidden` in the same way. If the guest session has been ended, the same point-of-use check returns `401` with `token`. Trusted mutations make the same session check. A write already past the point-of-use check when the host ends the session or downgrades can still complete.

Changing the permission does not rotate the guest link, token, cookies, or sessions. The server wakes every open guest event stream so each phone receives the new `guestFullControl`, `guestSources`, and `guestMic` values without pairing again.

## New trusted link

New QR code in Settings replaces the trusted token and drops every trusted session. Trusted event streams and the microphone socket close, the old link returns `401` with `token`, and pending trusted writes are rejected at the point of use. A microphone socket still waiting to send `hello` receives the `token` error instead of `ready`. Each phone has to scan the new code. The guest link, code, cookies, and streams are unaffected, as are the port and the certificate.

## State payload

`GET api/state` returns one JSON state snapshot. `GET api/events` is a server-sent event stream. It starts with `retry: 1500`, sends an initial snapshot, then sends `data:` messages containing the same JSON payload when the payload changes. When only the playback position, tempo, microphone level, or a request's percent changes, it sends a smaller `event: tick` message instead: `{hasNow, playing, positionMs, tempo, micLevel, micActive, requests?}`, where `requests` is `[{id, percent}]` for the requests with a percent. The stream polls every 500 ms. Guest streams are also woken immediately after a permission change.

| Field | Type | Notes |
| ----- | ---- | ----- |
| `guest` | boolean | `false` for a trusted phone, `true` for a guest |
| `guestFullControl` | boolean | Current guest permission in a guest snapshot. It is `false` in trusted snapshots. |
| `guestSources` | array | Guest snapshots only: `library`, `youtube`, and online source identifiers the host opened. Omitted when none is open |
| `guestMic` | string | Guest snapshots only: `off`, `ask`, or `allow` |
| `micRevision` | number | Guest snapshots only. Changes when a guest's `api/mic` status may have changed, so the client reads it again. Omitted while `0` |
| `version` | number | State payload version, currently `1` |
| `language` | string | App language code. The embedded client ignores it and follows the browser language, matched against the codes `/api/i18n` reports, falling back to `en` |
| `now` | object or null | Current playback. Null when no song is loaded. |
| `now.songId` | string | Current song identifier |
| `now.title` | string | Current title, or an empty string when unknown |
| `now.artist` | string | Current artist, or an empty string when unknown |
| `now.cover` | string | Cover path of an online song. Omitted for a library song, whose cover is `api/art/<songId>`, and without a cover |
| `now.playing` | boolean | Whether playback is playing |
| `now.positionMs` | number | Playback position in milliseconds |
| `now.durationMs` | number | Duration in milliseconds, or zero when unknown |
| `now.volume` | number | Output volume in `[0, 1]` |
| `now.stems` | boolean | Whether separated stems or multitrack preview stems are available |
| `now.vocals` | number | Vocal stem level in `[0, 1]`. For a multitrack preview, the loudest vocal stem |
| `now.accompaniment` | number | Accompaniment level in `[0, 1]`. In four-stem mode it is the maximum of the drums, bass, and other levels. |
| `now.pitch` | number | Pitch shift in semitones |
| `now.tempo` | number | Tempo rate |
| `lyrics` | object or null | Lyrics for the current song. Null when unavailable. |
| `lyrics.songId` | string | Song identifier for these lyrics |
| `lyrics.offsetMs` | number | Lyrics offset in milliseconds. A positive offset shows lyrics earlier: the line at `positionMs + offsetMs` is current |
| `lyrics.timing` | string | `word`, `line`, or `plain` |
| `lyrics.lines` | array | Lyric lines |
| `lyrics.lines[].timeMs` | number | Line start time in milliseconds |
| `lyrics.lines[].text` | string | Line text |
| `lyrics.lines[].roman` | string | Optional pronunciation, supplied by the lyrics or else generated. Generated pronunciation arrives in a later state message, once it is ready. Each phone keeps its own choice to show it. Omitted when empty or when it only repeats `text`. |
| `lyrics.lines[].words` | array | Optional word timing. Omitted when the line has none. Words with blank text are left out. |
| `lyrics.lines[].words[].timeMs` | number | Word start time in milliseconds, on the same clock as the line's `timeMs` |
| `lyrics.lines[].words[].endMs` | number | Word end time in milliseconds |
| `lyrics.lines[].words[].text` | string | Word or syllable text without surrounding spaces |
| `lyrics.lines[].words[].roman` | string | Optional pronunciation of this word, aligned as on the stage. Omitted when empty or when it only repeats `text`. When no word has one, the client shows the line's `roman` under the line. |
| `lyrics.lines[].words[].space` | boolean | A space separates this word from the next, by the stage's spacing rule. Omitted when `false`. |
| `lyrics.lines[].words[].joinsNext` | boolean | The next word is a further syllable of the same word, so the client does not wrap between them. Omitted when `false`. |
| `queue` | array | Pending queue entries. Empty when the queue is empty. |
| `queue[].id` | string | Queue entry identifier |
| `queue[].songId` | string | Song identifier |
| `queue[].title` | string | Song title, or an empty string when unknown |
| `queue[].artist` | string | Song artist, or an empty string when unknown |
| `queue[].singer` | string | Optional singer name. Omitted when empty. |
| `rotation` | object | Singer rotation state |
| `rotation.active` | boolean | `true` when rotation is active, singers are configured, or any queue entry has a singer |
| `rotation.singers` | array or null | Singer names. Null when the backend does not provide a list. |
| `microphone` | object | Trusted-only microphone state. This field is omitted for guests. |
| `microphone.enabled` | boolean | Whether the computer's microphone or a phone is on |
| `microphone.running` | boolean | Whether the monitor is running |
| `microphone.gain` | number | Microphone gain in `[0, 4]`, on top of a fixed +14 dB for phone microphones. Gain, reverb, and the pop filter set here are saved as the desktop settings. |
| `microphone.reverb` | number | Reverb amount in `[0, 1]` |
| `microphone.popFilter` | boolean | Whether the pop filter is enabled |
| `microphone.level` | number | Current input level in `[0, 1]` |
| `microphone.error` | string | Optional microphone error code. Omitted when empty. |
| `micActive` | boolean | Whether any phone is singing. Always `false` for guests. |
| `requests` | array | Requests being prepared, oldest first. Every phone sees them |
| `requests[].id` | string | Request identifier |
| `requests[].title`, `requests[].artist` | string | From the catalog |
| `requests[].singer` | string | Omitted when empty |
| `requests[].cover` | string | Cover path. Omitted without a cover |
| `requests[].songId` | string | Library song. Omitted until the track is imported |
| `requests[].sourceId`, `requests[].trackId` | string | Set for a request that imports an online track |
| `requests[].status` | string | `waiting` (for its download), `downloading`, `waitingSeparation`, `separating`, or `failed` |
| `requests[].percent` | number | Progress of `downloading` or `separating`, 1 to 100. Omitted otherwise |

## Persisted guest settings

| Config key | Type | Default | Meaning |
| ---------- | ---- | ------- | ------- |
| `guest_full_control` | boolean | `false` | `false` is Requests Only. `true` is Full Control. |
| `guest_sources` | array | `["library"]` | Where guests may request songs from: `library`, `youtube`, and online source identifiers. |
| `guest_microphone` | string | `ask` | `off`, `ask`, or `allow`. |
| `guest_qr_visible` | boolean | `false` | Whether the stage QR for guest requests should be visible. |

## Persisted request setting

| Config key | Type | Default | Meaning |
| ---------- | ---- | ------- | ------- |
| `phone_separate_requests` | boolean | `true` | Separate a requested song before it joins the queue. |

### Guest QR and session lifecycle

- Hiding or showing the stage QR changes only visibility. The guest link, cookies, and streams keep working, and the link is unchanged.
- End Guest Session closes guest streams. Guest sessions and pairing with the old link then return `401` with `token`, the old code returns `403` with `wrongCode`, and pending guest writes are rejected at the point of use. The QR is hidden and `guest_qr_visible` is saved as `false`. `guest_full_control`, `guest_sources`, and `guest_microphone` are kept; microphone answers are not. Trusted pairing is unaffected.
- On restart, the persisted guest settings are restored. Tokens and sessions are never persisted, so a visible QR gets a fresh link and old cookies are rejected.
- When LAN addresses change, the service rebinds its listeners. The stage QR is shown only while its address is bound. Tokens and sessions survive rebinding, so the same link works again when the address returns. The Settings switch does not turn off while offline.
