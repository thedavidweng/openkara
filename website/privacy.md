---
title: Privacy Policy
description: Privacy Policy for the OpenKara website and the desktop, iPhone, and iPad apps.
---

# Privacy Policy

This policy explains what data the OpenKara website, desktop app, and iPhone and iPad app use, where that data is processed, and how users can remove it.

**Last updated:** January 1, 2027

## Scope

This Privacy Policy applies to the OpenKara website, the OpenKara desktop application, and the OpenKara app for iPhone and iPad. OpenKara is a karaoke app that helps users prepare and play karaoke tracks from music they already own.

The OpenKara project does not operate a hosted backend service for the core desktop workflow. Most processing happens directly on the user's device.

## Project Operator

OpenKara is maintained as an open-source software project and website. Unless a separate commercial entity or support agreement is expressly identified for a given distribution channel, references in this policy to "OpenKara," "we," or "the project" mean the maintainers of the OpenKara project and the public website at [openkara.blahaj.uk/](https://openkara.blahaj.uk/).

## Website Data

The public OpenKara website is used to describe the project, provide downloads, and link to source code and documentation.

The project itself does not intentionally collect personal data through the website beyond what is normally included in standard web server logs or analytics provided by the site host. If the site is hosted by a third party such as GitHub Pages, that host may process technical information like IP address, browser information, or access logs under the host's own policies.

## Data We Do Not Intentionally Collect

OpenKara does not intentionally collect advertising identifiers, behavioral profiles, contact lists, precise location, payment card details, or the contents of a user's music library through an OpenKara-operated backend for the normal desktop workflow.

If a user chooses to interact with a third-party service through OpenKara, any information transferred to that provider is governed by the provider's own policies and by the permissions the user grants.

## Desktop App Data

OpenKara stores karaoke library data locally on the user's device. This may include song metadata, lyrics, cached stems, artwork, local configuration, and remote-library working copies.

OpenKara accesses local files only to provide app features requested by the user, such as importing songs, reading metadata, rendering lyrics, creating karaoke stems, or syncing a user-selected remote library.

## iPhone And iPad App

This section describes the OpenKara app for iPhone and iPad. Where it differs from the rest of this policy, this section applies to that app.

The app has no account and shows no ads. It contains no analytics or tracking tools, and it does not send your music files to an OpenKara server. The project runs no server for the app, so the project itself receives no data from it.

**On your device.** The app stores its library in its own storage: songs, song details, covers, lyrics, playlists, and your settings. This data can be part of your device backup, including iCloud Backup if you use it.

**Google Drive (read-only).** You can connect Google Drive to play songs and karaoke libraries stored there. The app asks for Google's read-only Drive permission and downloads the selected library, songs, and stems to your device. It does not write to or upload files to Google Drive. Google sees your account and the requests the app makes; the app stores only a refresh token in your device's Keychain, and disconnecting deletes that token and revokes Google's access. OpenKara's use of Google API information follows the Google API Services User Data Policy, including its Limited Use requirements.

**Lyrics lookup.** When the app needs lyrics that are not stored with a song, it looks for them online. It sends the song's title, artist, album, and length to these services:

- [LRCLIB](https://lrclib.net)
- LrcAPI (`api.lrc.cx`)
- AMLL (`api.amll.dev`)

As with any internet request, each service also sees your IP address. The request carries no name, account, or device identifier. The project does not run these services, and each handles requests under its own policy. The app keeps the lyrics it finds on your device.

The app has no switch for this lookup yet. It does not look up a song that has no title or no artist. While your device is offline, nothing is sent.

**Deleting your data.** Delete the app to remove its library, Google Drive connection, and settings from your device. Disconnecting Google Drive in the app removes the local token and revokes access where Google is reachable. Copies in your device backups stay until you delete those backups.

## Cloud Provider Data

This section applies to the desktop app. The iPhone and iPad app connects only to Google Drive, as described above.

When a user connects Google Drive, Dropbox, WebDAV, or another remote storage provider supported by OpenKara, the app accesses only the data required to browse, create, read, update, sync, or remove files that belong to that OpenKara remote library.

For OAuth-based providers, OpenKara may receive account-identifying information such as an email address or stable account identifier so the connected account can be distinguished inside the app.

OpenKara does not use provider data for advertising, profiling, resale, or unrelated analytics.

If OpenKara receives information from Google APIs, OpenKara's use and transfer of that information to any other app will comply with the Google API Services User Data Policy, including its Limited Use requirements.

## Credential Storage

OpenKara stores sensitive remote-library credentials on the user's device using the operating system credential store where available, such as macOS Keychain, Windows Credential Manager, the Linux system keyring, or the iOS Keychain.

Non-sensitive library registration metadata may be stored in the app's local configuration files so the user can reconnect to the same local or remote library later.

The official OAuth client metadata bundled with a desktop release may identify the OpenKara application itself, but it is separate from each user's own tokens. User-specific refresh and access tokens are intended to stay on that user's device in OS-managed secure storage.

## Lyrics And Network Requests

OpenKara may make network requests to fetch timed lyrics or to access remote storage providers that the user explicitly connects. Those requests are made only to deliver user-requested app features.

When you open Discover in the Online Sources settings, OpenKara asks GitHub for the public repositories that offer community sources. The request does not contain your library or your searches.

Music separation, local playback, and local library management do not require sending the user's songs to an OpenKara-operated server.

## Security

OpenKara is designed so that core processing happens on the user's own device, and sensitive remote-library credentials are stored using platform security features where available. However, no software or storage mechanism can guarantee absolute security.

Users remain responsible for protecting their devices, operating system accounts, backups, and any third-party cloud accounts they connect to OpenKara.

## Sharing

The OpenKara project does not sell or broker user data. User files, lyrics caches, and remote-library credentials are not sent to an OpenKara-operated backend because the project does not run one for the core desktop app.

Data may be transferred directly between the user's device and the third-party services the user chooses to use, such as Google Drive, Dropbox, or a WebDAV server.

## Retention And Deletion

Users control retention by deleting local library data, removing app configuration, or disconnecting a remote library inside OpenKara.

Users can also revoke OAuth access from the relevant provider account settings, which invalidates the app's access tokens.

Because the project does not run a central account system for the core desktop workflow, data deletion usually means removing local app data, deleting synchronized files from the user's chosen storage provider, and revoking provider access where applicable.

## Children's Privacy

OpenKara is not specifically directed to children. If a user is not legally permitted to authorize third-party services or manage content rights in their jurisdiction, they should use OpenKara only with appropriate permission from a parent, guardian, or other authorized adult.

## Changes To This Policy

This Privacy Policy may be updated as OpenKara's website, cloud integrations, or compliance obligations change. The latest published version on the OpenKara website is the current version for new uses of the website and app.

## Open Source

The OpenKara desktop app is distributed as open-source software. The source code of the iPhone and iPad app is public under its own license. Both are publicly available, and users can review how local data handling, credential storage, and remote-library syncing work in the repository.

## Contact

For project questions, bug reports, or privacy-related concerns, email [david@blahaj.uk](mailto:david@blahaj.uk). You can also use the GitHub repository issue tracker or see the [Support page](/support/).
