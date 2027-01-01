# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/).

## [0.38.0](https://github.com/thedavidweng/openkara/compare/v0.37.1...v0.38.0) (2027-01-01)


### Features

* **website:** add a Chinese landing page at /zh/ ([a64fb3c](https://github.com/thedavidweng/openkara/commit/a64fb3c1f4b8679ddf61f2c4358e085d4967d780))


### Documentation

* **website:** add the support email address ([edf0fb8](https://github.com/thedavidweng/openkara/commit/edf0fb8c809a8ea9e974debc1e39a102575a3b0e))
* **website:** cover mobile Google Drive access in privacy and support ([71ed81b](https://github.com/thedavidweng/openkara/commit/71ed81b57b16caf6b8cde153f6fcaa3492dd1d28))
* **website:** cover the iPhone and iPad app in the privacy policy and add a support page ([b5cf6ed](https://github.com/thedavidweng/openkara/commit/b5cf6ed597de6fcf1df4a78e101d481446a75c08))
* **website:** link pages with their served trailing-slash paths ([2fdafee](https://github.com/thedavidweng/openkara/commit/2fdafee18521921b324daaacbeb46c995a93fe1a))

## [0.37.1](https://github.com/thedavidweng/openkara/compare/v0.37.0...v0.37.1) (2027-01-01)


### Bug Fixes

* **ui:** trim redundant settings text and stop layout shifts ([#967](https://github.com/thedavidweng/openkara/issues/967)) ([aa43c9a](https://github.com/thedavidweng/openkara/commit/aa43c9ae2db270a8a70202846554c3e798818260))

## [0.37.0](https://github.com/thedavidweng/openkara/compare/v0.36.0...v0.37.0) (2027-01-01)


### Features

* compare duplicate cloud libraries and share one snapshot core ([#1032](https://github.com/thedavidweng/openkara/issues/1032)) ([5a8230a](https://github.com/thedavidweng/openkara/commit/5a8230ae5d77e14b7a3e29eba9da3c5ffa6ec9d9))


### Bug Fixes

* **catalog:** do not count slow storage as a stalled download ([#1031](https://github.com/thedavidweng/openkara/issues/1031)) ([f7cbefc](https://github.com/thedavidweng/openkara/commit/f7cbefc0f77e790c5eea83446bc20ec16e838917))


### Documentation

* **adr:** record the FFT, ONNX Runtime binding and GPU check decisions ([#1026](https://github.com/thedavidweng/openkara/issues/1026)) ([0dee0b0](https://github.com/thedavidweng/openkara/commit/0dee0b0be3422fdbcd74d40159b95363d45ef1d6))

## [0.36.0](https://github.com/thedavidweng/openkara/compare/v0.35.1...v0.36.0) (2026-12-31)


### Features

* **website:** add accessible mobile menu disclosure to SiteHeader ([#1018](https://github.com/thedavidweng/openkara/issues/1018)) ([064d68f](https://github.com/thedavidweng/openkara/commit/064d68f652d6041e1ece7277c2b565e53b805a00))


### Bug Fixes

* **phone:** route banner and pairing errors through mounted live-alert ([#1021](https://github.com/thedavidweng/openkara/issues/1021)) ([1e7012b](https://github.com/thedavidweng/openkara/commit/1e7012b6f75207ea08e4647d856e38c11ece27c9))
* **phone:** unify slider sync helper and decouple label from value readout ([#1020](https://github.com/thedavidweng/openkara/issues/1020)) ([268bd21](https://github.com/thedavidweng/openkara/commit/268bd218833b1a3da4f803ac462aa878ad51f67f))
* **separator:** validate WebGPU output and harden the ONNX Runtime binding ([#1024](https://github.com/thedavidweng/openkara/issues/1024)) ([4a8ec9a](https://github.com/thedavidweng/openkara/commit/4a8ec9a8efb77bf3160e3c5fbc608cf90feb5f6d))


### Performance

* **catalog:** parallelize offline downloads and coalesce index writes ([#1019](https://github.com/thedavidweng/openkara/issues/1019)) ([4553e47](https://github.com/thedavidweng/openkara/commit/4553e47e01e7826f67e5eff68ecbceee732e670d))
* **itunes,ui:** deduplicate album artwork URLs and bound cover fetch concurrency ([#1023](https://github.com/thedavidweng/openkara/issues/1023)) ([efb426e](https://github.com/thedavidweng/openkara/commit/efb426ec40fc9643c183f4dcff4da28b7ddf3ab4))

## [0.35.1](https://github.com/thedavidweng/openkara/compare/v0.35.0...v0.35.1) (2026-12-31)


### Bug Fixes

* **phone:** keep playback from scrolling a focused lyric under the mask ([c894167](https://github.com/thedavidweng/openkara/commit/c894167a46963f72b4cf17e41d0f27c312a4a8da))


### Performance

* **itunes:** persist cloud library cache and reuse DAAP sessions ([#1016](https://github.com/thedavidweng/openkara/issues/1016)) ([9664104](https://github.com/thedavidweng/openkara/commit/966410492362db8ca09114a69b662dc3123a3928))

## [0.35.0](https://github.com/thedavidweng/openkara/compare/v0.34.3...v0.35.0) (2026-12-30)


### Features

* **apple,itunes:** protocol 2.5 native media, built-in iTunes Library, native Apple backend, and encrypted credential vault ([#1009](https://github.com/thedavidweng/openkara/issues/1009)) ([243db2c](https://github.com/thedavidweng/openkara/commit/243db2ceb960ff736a0433d48375e0d3eb1a5f2d))
* **apple:** embed macOS provisioning profile and add native MusicKit bridge ([#1010](https://github.com/thedavidweng/openkara/issues/1010)) ([bc960c8](https://github.com/thedavidweng/openkara/commit/bc960c82d409b11ad17856f61ebdb1093bea6836))
* **library:** tag songs with every language they use ([#1005](https://github.com/thedavidweng/openkara/issues/1005)) ([04c8e13](https://github.com/thedavidweng/openkara/commit/04c8e136754ea2baf774960b41d208ebd5cf4198))
* **lyrics:** choose word-timed lyrics across sources and let the user switch ([#1001](https://github.com/thedavidweng/openkara/issues/1001)) ([283f422](https://github.com/thedavidweng/openkara/commit/283f42230715dcfbfa5bd581e9d8bc73ad7c3436))
* **lyrics:** time the words of line-timed lyrics on this computer ([#1008](https://github.com/thedavidweng/openkara/issues/1008)) ([97e05f6](https://github.com/thedavidweng/openkara/commit/97e05f69ededfd0b2d1f9819c646298b78acb3ee))


### Bug Fixes

* **cache:** wait for a locked database when it opens ([#1007](https://github.com/thedavidweng/openkara/issues/1007)) ([ee049e4](https://github.com/thedavidweng/openkara/commit/ee049e418178ca28d2cec9df35dfff4884722447))
* **itunes:** sync MZDaap cloud playlists, filter ITLibrary folders, and resolve hybrid smart playlists and covers ([70f1357](https://github.com/thedavidweng/openkara/commit/70f13576363c7f8ed7e60600da39e3282bed23d6))
* **phone:** add lyrics scroll padding and preserve focus on live updates ([2d75f1d](https://github.com/thedavidweng/openkara/commit/2d75f1d31d3ceebe41e28ddb507186f2d1993e00))
* **phone:** unlock document scrolling and natural flow on short viewports ([eaba6a9](https://github.com/thedavidweng/openkara/commit/eaba6a9f5cc6cc79dffe386ade11ccc09ed74ff7))

## [0.34.3](https://github.com/thedavidweng/openkara/compare/v0.34.2...v0.34.3) (2026-12-30)


### Bug Fixes

* **phone:** enforce playlist section authorization on guest playlist detail requests ([f472be4](https://github.com/thedavidweng/openkara/commit/f472be464106ac696db21a7aacd51de376955fad))
* **phone:** extend shared dark-mode control tokens for 3:1 non-text contrast ([84a3238](https://github.com/thedavidweng/openkara/commit/84a3238f00080380197a045f9746ade70170e059))
* **phone:** make pairing form accessible with explicit submit, focus transfer, ARIA errors, and focus ring ([33b12cb](https://github.com/thedavidweng/openkara/commit/33b12cbcbc6a88137d49d69dce76cbf67c540fe7))
* **sources:** validate QR sign-in browser URLs against manifest origins ([1ea2513](https://github.com/thedavidweng/openkara/commit/1ea2513b39621f6b1e60a09afdf523ff9ecbd4cc))
* **website:** keep DownloadButton status region mounted and transfer focus on fallback ([cacfadd](https://github.com/thedavidweng/openkara/commit/cacfaddbe842bffd7827fe6c7bcb1d94661cfc3b))
* **website:** surface demo frame focus ring and route mirror focus ([af4a232](https://github.com/thedavidweng/openkara/commit/af4a23248797e8aab7b59c84c31f4581c3757450))


### Performance

* **ui:** scope cover and ambient art updates with per-key reactive signals ([eaaf1d6](https://github.com/thedavidweng/openkara/commit/eaaf1d60caab4d98194d282cb939672715fa1bf7))

## [0.34.2](https://github.com/thedavidweng/openkara/compare/v0.34.1...v0.34.2) (2026-12-29)


### Bug Fixes

* **phone:** require CSRF header and JSON content type on pairing ([7b477c7](https://github.com/thedavidweng/openkara/commit/7b477c7316ecdc2e85b82a1fde380f8d0585f87b))


### Performance

* **shell:** add bounded query view cache with prefix narrowing ([52de06b](https://github.com/thedavidweng/openkara/commit/52de06b0c8992735006c7295b46aec60c77ffbd4))

## [0.34.1](https://github.com/thedavidweng/openkara/compare/v0.34.0...v0.34.1) (2026-12-29)


### Bug Fixes

* **sourcehost:** strip MusicKit credentials on cross-origin redirects ([a1ebb44](https://github.com/thedavidweng/openkara/commit/a1ebb443eb273a4a5a4b0aab55b4420869f09eda))

## [0.34.0](https://github.com/thedavidweng/openkara/compare/v0.33.0...v0.34.0) (2026-12-29)


### Features

* **audience:** fill the stage between songs and scale it to the screen ([#988](https://github.com/thedavidweng/openkara/issues/988)) ([4a17f86](https://github.com/thedavidweng/openkara/commit/4a17f863df0a9d3eadc11629922d310a50953e26))


### Documentation

* **adr:** share the core with a mobile edition and merge libraries by item ([#987](https://github.com/thedavidweng/openkara/issues/987)) ([f3cd16b](https://github.com/thedavidweng/openkara/commit/f3cd16b5bb942882319b4199bf1cdfdd571aee24))
* **website:** drop the outdated Dropbox domain note ([#971](https://github.com/thedavidweng/openkara/issues/971)) ([cfdb12f](https://github.com/thedavidweng/openkara/commit/cfdb12f42f6cbfc3c4e825ff4c1b8da6bcc2351e))

## [0.33.0](https://github.com/thedavidweng/openkara/compare/v0.32.1...v0.33.0) (2026-12-27)


### Features

* **phone:** preserve keyboard focus and unify live status announcements ([#957](https://github.com/thedavidweng/openkara/issues/957)) ([919dbcd](https://github.com/thedavidweng/openkara/commit/919dbcd2b7b16e8a4bc3f1c9cca6e1570aed4ad8))


### Bug Fixes

* **phone:** make mic panel vertically scrollable with safe flex centering ([#958](https://github.com/thedavidweng/openkara/issues/958)) ([f95b7ff](https://github.com/thedavidweng/openkara/commit/f95b7ff176b2b6257ca08c4f6553eac0e8fdf68d))
* **phone:** raise lyrics contrast, add forced-colors progress, and use ruby markup ([#960](https://github.com/thedavidweng/openkara/issues/960)) ([2179631](https://github.com/thedavidweng/openkara/commit/21796310a3dab09a384e4f871d97421e8c76d4cd))


### Performance

* **remote:** modularize cache and speed stem reconciliation ([#963](https://github.com/thedavidweng/openkara/issues/963)) ([ba05122](https://github.com/thedavidweng/openkara/commit/ba05122ecf6ffb5cc3153615cf6267950faf08a9))
* **separator:** split service and accelerate stem pipeline ([#966](https://github.com/thedavidweng/openkara/issues/966)) ([3cb4736](https://github.com/thedavidweng/openkara/commit/3cb4736ebcec76071931e0d40e4d947307a763b4))
* **stage:** split lyrics views and optimize transitions ([#965](https://github.com/thedavidweng/openkara/issues/965)) ([d225fe8](https://github.com/thedavidweng/openkara/commit/d225fe840128dcfce9e88114f7128946a116c161))


### Refactoring

* **audio:** split engine and optimize DSP hot paths ([#964](https://github.com/thedavidweng/openkara/issues/964)) ([2afd0f8](https://github.com/thedavidweng/openkara/commit/2afd0f83ce932842e2f9075a5b70fca5338085dc))

## [0.32.1](https://github.com/thedavidweng/openkara/compare/v0.32.0...v0.32.1) (2026-12-27)


### Documentation

* **agents:** load path-specific rules only where they apply ([#956](https://github.com/thedavidweng/openkara/issues/956)) ([3cc7a22](https://github.com/thedavidweng/openkara/commit/3cc7a228bc4bebc1059e879f8285214a86aec66e))

## [0.32.0](https://github.com/thedavidweng/openkara/compare/v0.31.0...v0.32.0) (2026-12-26)


### Features

* **audience:** fill the screen with the YouTube video ([#952](https://github.com/thedavidweng/openkara/issues/952)) ([ecc862d](https://github.com/thedavidweng/openkara/commit/ecc862d76714c385453a03e88ec37c371b05a607))


### Bug Fixes

* **audience:** show video controls over videos and keep the controls while in use ([#950](https://github.com/thedavidweng/openkara/issues/950)) ([74b34cd](https://github.com/thedavidweng/openkara/commit/74b34cd7694674b8aa927648a2b2393a6d6f4143))
* **lyrics:** keep the lyrics toolbar visible while its menus are open ([#949](https://github.com/thedavidweng/openkara/issues/949)) ([e2e4c72](https://github.com/thedavidweng/openkara/commit/e2e4c727e37eedbb1e0a02d051da5b5b61d4cec1))
* **website:** show the demo on machines with late timers ([#953](https://github.com/thedavidweng/openkara/issues/953)) ([b1c40a8](https://github.com/thedavidweng/openkara/commit/b1c40a89b5ae826b8cc9e2e0e1f853e0d376e390))
* **youtube:** report why a link cannot play correctly ([#955](https://github.com/thedavidweng/openkara/issues/955)) ([2220efc](https://github.com/thedavidweng/openkara/commit/2220efc82139de1b5306fea459795b089941defc))

## [0.31.0](https://github.com/thedavidweng/openkara/compare/v0.30.1...v0.31.0) (2026-12-26)


### Features

* make the app and the website demo accessible ([#947](https://github.com/thedavidweng/openkara/issues/947)) ([9d43060](https://github.com/thedavidweng/openkara/commit/9d43060a72caf1ca08f0050a0cbb1e1f55441d80))

## [0.30.1](https://github.com/thedavidweng/openkara/compare/v0.30.0...v0.30.1) (2026-12-25)


### Bug Fixes

* **website:** keep the phone keyboard closed unless the demo takes text ([#945](https://github.com/thedavidweng/openkara/issues/945)) ([9719e25](https://github.com/thedavidweng/openkara/commit/9719e2523f1243aca6ce929efe23cb68b31c06e3))

## [0.30.0](https://github.com/thedavidweng/openkara/compare/v0.29.1...v0.30.0) (2026-12-25)


### Features

* **website:** redesign the site and make the demo interactive ([#943](https://github.com/thedavidweng/openkara/issues/943)) ([0d8533c](https://github.com/thedavidweng/openkara/commit/0d8533c8edd18497b8a31524ce382ea7f0fbce22))

## [0.29.1](https://github.com/thedavidweng/openkara/compare/v0.29.0...v0.29.1) (2026-12-25)


### Bug Fixes

* **pages:** use one Go toolchain for the demo build ([#942](https://github.com/thedavidweng/openkara/issues/942)) ([a00121a](https://github.com/thedavidweng/openkara/commit/a00121a6b06c3c373af18a1f444ec59075c87b34))
* **updates:** translate the update window into Indonesian, Thai and Vietnamese ([#939](https://github.com/thedavidweng/openkara/issues/939)) ([8a881a8](https://github.com/thedavidweng/openkara/commit/8a881a844d9a024b91dcbf88e99670d8f4f986b8))
* **website:** build with plain Vite and stabilize timing-sensitive tests ([#941](https://github.com/thedavidweng/openkara/issues/941)) ([7148927](https://github.com/thedavidweng/openkara/commit/7148927102fa46cd76dce549e8b49fb49031ba18))

## [0.29.0](https://github.com/thedavidweng/openkara/compare/v0.28.2...v0.29.0) (2026-12-25)


### Features

* **lyrics:** add karaoke, line-by-line, and audience lyric video styles ([#921](https://github.com/thedavidweng/openkara/issues/921)) ([309b856](https://github.com/thedavidweng/openkara/commit/309b856be13ac54a2f68cb866ea3e8b476e02472))
* **lyrics:** show duets, intros and interludes as they are sung ([#901](https://github.com/thedavidweng/openkara/issues/901)) ([01c80a3](https://github.com/thedavidweng/openkara/commit/01c80a323e302ed4ad7528125fdb0ea164e42f25))
* **phone:** add visually hidden panel h1 landmarks and split mic live regions ([#905](https://github.com/thedavidweng/openkara/issues/905)) ([9ee981e](https://github.com/thedavidweng/openkara/commit/9ee981eef500fbd37316a67b6458515dd012dbc9))
* **phone:** adjust the microphone from the player bar and show pronunciation ([#922](https://github.com/thedavidweng/openkara/issues/922)) ([560a9e8](https://github.com/thedavidweng/openkara/commit/560a9e8022194cb3ff52a462ae034ab2186ce74d))
* **phone:** give each singing phone its own volume ([#926](https://github.com/thedavidweng/openkara/issues/926)) ([70fd971](https://github.com/thedavidweng/openkara/commit/70fd971cf7190939bded043cae4be5e4b06daee4))
* **phone:** let four phones sing at once ([#925](https://github.com/thedavidweng/openkara/issues/925)) ([e10739d](https://github.com/thedavidweng/openkara/commit/e10739daac8a75d75c1e89d93a0cb72dc02ce790))
* **phone:** let the host choose guest sources and microphone access ([#918](https://github.com/thedavidweng/openkara/issues/918)) ([1148474](https://github.com/thedavidweng/openkara/commit/1148474b445163fa7c265c0613d442313da73b52))
* **phone:** request online songs and prepare them before queueing ([#915](https://github.com/thedavidweng/openkara/issues/915)) ([ba4bf79](https://github.com/thedavidweng/openkara/commit/ba4bf79f60305e949a0a17ae42a70b39c15454fe))
* **phone:** word-by-word lyrics, drag to reorder, and a mini player ([#914](https://github.com/thedavidweng/openkara/issues/914)) ([3aaed6d](https://github.com/thedavidweng/openkara/commit/3aaed6da82ff4067fc7315b32f63fa6e130b59e9))
* **player:** change the volume by scrolling over it ([#927](https://github.com/thedavidweng/openkara/issues/927)) ([9b6c86a](https://github.com/thedavidweng/openkara/commit/9b6c86a7707fb4a4c90a8d0d28369bcdd8112865))
* **settings:** fit phone pairing in the window and offer a new QR code ([#913](https://github.com/thedavidweng/openkara/issues/913)) ([9b97986](https://github.com/thedavidweng/openkara/commit/9b979861616253a6284bc8640653889cab0166c2))
* **sources:** add registries from GitHub repositories and from this computer ([#929](https://github.com/thedavidweng/openkara/issues/929)) ([8cac3db](https://github.com/thedavidweng/openkara/commit/8cac3dbd4f2eb786e87d995688090c1acd07c29c))
* **sources:** browse, like and sing songs from an online source in one place ([#900](https://github.com/thedavidweng/openkara/issues/900)) ([373d8cc](https://github.com/thedavidweng/openkara/commit/373d8ccb6c68ece7543db413edac924d19eb3904))
* **sources:** download songs and sing them offline ([#910](https://github.com/thedavidweng/openkara/issues/910)) ([f0de570](https://github.com/thedavidweng/openkara/commit/f0de57091d10818933be079924344dee1f119fe0))
* **sources:** finish a QR sign-in in the browser ([#904](https://github.com/thedavidweng/openkara/issues/904)) ([ac48d69](https://github.com/thedavidweng/openkara/commit/ac48d6935f2519ea85fe0765ae98c155f11de1b9))
* **sources:** list community sources from GitHub ([#932](https://github.com/thedavidweng/openkara/issues/932)) ([d8b678f](https://github.com/thedavidweng/openkara/commit/d8b678f6795c2fe1daddf500cead915f5f634db7))
* **stage:** return from the lyrics to the source page ([#902](https://github.com/thedavidweng/openkara/issues/902)) ([68e7def](https://github.com/thedavidweng/openkara/commit/68e7def0f08cf61aa7c462fe72f8588442b28537))
* **updates:** check for and install updates from Settings ([#933](https://github.com/thedavidweng/openkara/issues/933)) ([8198f81](https://github.com/thedavidweng/openkara/commit/8198f81189ee136af0e6230bcff3704382d6d52f))


### Bug Fixes

* **audio:** end microphone howling ([#924](https://github.com/thedavidweng/openkara/issues/924)) ([ef3be1e](https://github.com/thedavidweng/openkara/commit/ef3be1e25012c6affb2d2f6a8b6ddaff2785f808))
* **audio:** play streamed MP3s past their first moment ([#930](https://github.com/thedavidweng/openkara/issues/930)) ([95ab2f1](https://github.com/thedavidweng/openkara/commit/95ab2f1cb3e9506cd8d9069b20fb625f2e71f3d4))
* **catalog:** let the service decide on offline downloads ([#911](https://github.com/thedavidweng/openkara/issues/911)) ([f2f5df1](https://github.com/thedavidweng/openkara/commit/f2f5df171149c279a87e12499ce7c3548c14896b))
* **library:** read GBK song tags and lyrics files ([#928](https://github.com/thedavidweng/openkara/issues/928)) ([6575d00](https://github.com/thedavidweng/openkara/commit/6575d00bccc60c406817a9ccc5ce71212aa32433))
* **lyrics:** keep syllables of a word together and label singers only when they change ([#899](https://github.com/thedavidweng/openkara/issues/899)) ([5db8470](https://github.com/thedavidweng/openkara/commit/5db84701b85fa10181054921078dff041b43a0aa))
* **phone:** cut the phone microphone's delay and raise its level ([#923](https://github.com/thedavidweng/openkara/issues/923)) ([c366cb2](https://github.com/thedavidweng/openkara/commit/c366cb2d2316ea135a5ff2d11bb474d9104bd764))
* **phone:** show focus in high-contrast mode and outline code cells ([#908](https://github.com/thedavidweng/openkara/issues/908)) ([3f28792](https://github.com/thedavidweng/openkara/commit/3f28792f5e8edd32fc9dbc1d6db9b3eb074817fe))
* **phone:** show the cover of a playing online song ([#919](https://github.com/thedavidweng/openkara/issues/919)) ([d8fc31c](https://github.com/thedavidweng/openkara/commit/d8fc31c05041c905d8f62b37b5447a7a37eb3d1c))
* **phone:** support keyboard and screen readers in seeking and focus mode ([#907](https://github.com/thedavidweng/openkara/issues/907)) ([1340fc2](https://github.com/thedavidweng/openkara/commit/1340fc2aa7dee41d05794955e5a1a528da96d58b))
* **settings:** name the source registry that failed to refresh ([#903](https://github.com/thedavidweng/openkara/issues/903)) ([39baf46](https://github.com/thedavidweng/openkara/commit/39baf463734c6a2dd5d9688f67fbee3dfd00ab2a))
* **sourcehost:** validate archive manifest origins and capabilities ([#906](https://github.com/thedavidweng/openkara/issues/906)) ([7c3d186](https://github.com/thedavidweng/openkara/commit/7c3d186abb742f3662597754da2f521e969dc59c))
* **sources:** make online sources work without manual steps ([#897](https://github.com/thedavidweng/openkara/issues/897)) ([76f2b55](https://github.com/thedavidweng/openkara/commit/76f2b551d05798cb9b7598c1ce0f31a232f19de4))
* **ui:** update the sidebar sync status in place ([#920](https://github.com/thedavidweng/openkara/issues/920)) ([367036d](https://github.com/thedavidweng/openkara/commit/367036d83ed2a5704c1c4006115b2c739f9ac4b6))
* **website:** load the demo's sample library again ([#912](https://github.com/thedavidweng/openkara/issues/912)) ([f872589](https://github.com/thedavidweng/openkara/commit/f872589661f206bb630ecf62cb5fa35204af9324))


### Performance

* **songsearch:** reuse the folding chain across searches ([#909](https://github.com/thedavidweng/openkara/issues/909)) ([4453d25](https://github.com/thedavidweng/openkara/commit/4453d254e660d195274270b62dada4996c5cf783))

## [0.28.2](https://github.com/thedavidweng/openkara/compare/v0.28.1...v0.28.2) (2026-12-22)


### Bug Fixes

* **catalog:** title untagged streaming imports from the source ([#894](https://github.com/thedavidweng/openkara/issues/894)) ([63be51f](https://github.com/thedavidweng/openkara/commit/63be51fade3dc2d331f614aef98956c07af2431b))
* **library:** list integrity issues newest first again ([#893](https://github.com/thedavidweng/openkara/issues/893)) ([96c6b0f](https://github.com/thedavidweng/openkara/commit/96c6b0fffe9ea74aeb113bd8774fa2d70df283cf))
* **lyrics:** do not record missing lyrics when a source times out ([#895](https://github.com/thedavidweng/openkara/issues/895)) ([633edeb](https://github.com/thedavidweng/openkara/commit/633edebf11545dc1f9cee97bbc2102fe40e042c1))
* **website:** match the vite alias to vite-plus 1.10.0 ([#892](https://github.com/thedavidweng/openkara/issues/892)) ([f8d4e13](https://github.com/thedavidweng/openkara/commit/f8d4e1364372121ae02584e71c51f311a1c3e2ae))


### Performance

* **catalog:** download streaming imports in parallel and commit in batches ([#891](https://github.com/thedavidweng/openkara/issues/891)) ([eb1ad6b](https://github.com/thedavidweng/openkara/commit/eb1ad6bfa6887852d062cfd7e714965aba577239))
* **library:** parallelize unsorted integrity scan with relative index ([#884](https://github.com/thedavidweng/openkara/issues/884)) ([1228bb2](https://github.com/thedavidweng/openkara/commit/1228bb282e5a37613d7ace1af1a271d7f4d0164e))
* **remote:** batch stem reconcile transactions and coalesce journal writes ([#885](https://github.com/thedavidweng/openkara/issues/885)) ([681f426](https://github.com/thedavidweng/openkara/commit/681f4264009f61d1934a3f2094674a09a7a9d1a8))
* **ui:** decode and blur covers off the UI thread ([#890](https://github.com/thedavidweng/openkara/issues/890)) ([779ba69](https://github.com/thedavidweng/openkara/commit/779ba69892fcc003f05bcf87aaf9e39848e1f0ce))

## [0.28.1](https://github.com/thedavidweng/openkara/compare/v0.28.0...v0.28.1) (2026-12-22)


### Bug Fixes

* load the separation engine in signed macOS builds and show its state ([#883](https://github.com/thedavidweng/openkara/issues/883)) ([3190728](https://github.com/thedavidweng/openkara/commit/31907287eaec782a88b309016f5250b428006c25))

## [0.28.0](https://github.com/thedavidweng/openkara/compare/v0.27.0...v0.28.0) (2026-12-21)


### Features

* add guest song requests to the lyrics stage ([#850](https://github.com/thedavidweng/openkara/issues/850)) ([1f680fd](https://github.com/thedavidweng/openkara/commit/1f680fdc36f9f7e4be2ed05d44b998095cc6b5ea))
* **phone:** pair guests with a four-digit stage code ([#876](https://github.com/thedavidweng/openkara/issues/876)) ([46ef957](https://github.com/thedavidweng/openkara/commit/46ef957044d869362576f7aee4cbcb4196b1f67c))
* **phone:** redesign the phone remote around lyrics ([#875](https://github.com/thedavidweng/openkara/issues/875)) ([e6e3d6b](https://github.com/thedavidweng/openkara/commit/e6e3d6b56ee79e904871b859e8559dae97349bd8))
* **search:** one matcher for desktop and phone song search ([#877](https://github.com/thedavidweng/openkara/issues/877)) ([209c41a](https://github.com/thedavidweng/openkara/commit/209c41abf3923e57f185ea19de8a3bcb673cce1c))


### Performance

* **catalog:** batch catalog identity hydration and indexed lookup ([#871](https://github.com/thedavidweng/openkara/issues/871)) ([70d5809](https://github.com/thedavidweng/openkara/commit/70d58099b6c542f07f3a8492465368880db2ca61))
* **lyrics,sourcehost:** stream TTML compilation and lighten source call path ([#873](https://github.com/thedavidweng/openkara/issues/873)) ([1e5301b](https://github.com/thedavidweng/openkara/commit/1e5301b13d9b1cce7443b5bb44c154a6fe64c718))
* **remote:** parallelize publishing and journal state ([#869](https://github.com/thedavidweng/openkara/issues/869)) ([5d441dd](https://github.com/thedavidweng/openkara/commit/5d441dd8f60a5c7d12af8238d29ce795bd86178f))
* **ui:** add persistent library index ([#870](https://github.com/thedavidweng/openkara/issues/870)) ([28f22ac](https://github.com/thedavidweng/openkara/commit/28f22acb48f994c4dfb197cc725f5dedb932c656))

## [0.27.0](https://github.com/thedavidweng/openkara/compare/v0.26.0...v0.27.0) (2026-12-20)


### Features

* **website:** add preview pause control, descriptive alt text, and focusable target ([#858](https://github.com/thedavidweng/openkara/issues/858)) ([82d4e8d](https://github.com/thedavidweng/openkara/commit/82d4e8ddfbc536a5f4e7d39b5050af9ec34d4a43))


### Bug Fixes

* **remote:** release rt.mu across remote sync I/O and hooks ([#864](https://github.com/thedavidweng/openkara/issues/864)) ([3bbaad9](https://github.com/thedavidweng/openkara/commit/3bbaad966481e0377065316296e7bb6b94a61902))
* **security:** enforce dial-time IP validation in registry and artwork fetchers ([#863](https://github.com/thedavidweng/openkara/issues/863)) ([db909f7](https://github.com/thedavidweng/openkara/commit/db909f72a3b2acc927de7864c4914e3f3358185d))
* **security:** enforce sourcehost media client on plugin fetches ([#853](https://github.com/thedavidweng/openkara/issues/853)) ([f38e60d](https://github.com/thedavidweng/openkara/commit/f38e60dadc1cf30436699f8ab9efadaaa268a2fc))
* **sourcehost:** enforce registry-scoped owner binding and credential isolation ([#859](https://github.com/thedavidweng/openkara/issues/859)) ([0ecacbc](https://github.com/thedavidweng/openkara/commit/0ecacbc463fc1edf27b32142e72e1ab9e1a29852))
* **website:** centralize header height token and root scroll-padding-top ([#856](https://github.com/thedavidweng/openkara/issues/856)) ([97a8660](https://github.com/thedavidweng/openkara/commit/97a866077e8ee77c5e91f176b1446eccb7d835d3))


### Performance

* **library:** batch song deletions in one transaction with secondary indexes ([#861](https://github.com/thedavidweng/openkara/issues/861)) ([695ee5b](https://github.com/thedavidweng/openkara/commit/695ee5b6957ffe614d4d7c659c08a37d2195d592))
* **lyrics:** parallelize online provider fetch and async cache upgrades ([#860](https://github.com/thedavidweng/openkara/issues/860)) ([7df1edd](https://github.com/thedavidweng/openkara/commit/7df1edd919c4a4ebc24ef77fa91c5d32697a3d21))
* **phone:** share SSE hub, split tick frames, and cache lyrics/rotation state ([#865](https://github.com/thedavidweng/openkara/issues/865)) ([c113332](https://github.com/thedavidweng/openkara/commit/c1133325041325543965aa5346865187201741fa))

## [0.26.0](https://github.com/thedavidweng/openkara/compare/v0.25.0...v0.26.0) (2026-12-20)


### Features

* **website:** extract shared SiteHeader, SkipLink, and Breadcrumb components ([#854](https://github.com/thedavidweng/openkara/issues/854)) ([379d159](https://github.com/thedavidweng/openkara/commit/379d1594daf98d631f59a14446bcd13cc7e763ec))


### Bug Fixes

* **catalog:** use os.CreateTemp and sanitized extensions in downloadMedia ([#852](https://github.com/thedavidweng/openkara/issues/852)) ([78cc504](https://github.com/thedavidweng/openkara/commit/78cc504c46eac5e095fbc2431ebb5d2f9a12f305))
* **ci:** serialize uploads of release checksums ([#844](https://github.com/thedavidweng/openkara/issues/844)) ([352cfdd](https://github.com/thedavidweng/openkara/commit/352cfdd0dfb01e910031ad14fa1a7dbd887f92cf))
* **website:** add two-color focus ring and high-contrast border tokens ([#855](https://github.com/thedavidweng/openkara/issues/855)) ([3212e27](https://github.com/thedavidweng/openkara/commit/3212e27bd34c5a6d19a1d5d8fb322a954ddebd88))


### Performance

* **stage:** keep lyrics widgets mounted across active line transitions ([#862](https://github.com/thedavidweng/openkara/issues/862)) ([28fe2f4](https://github.com/thedavidweng/openkara/commit/28fe2f47e5635a0292bc4b73ded7b2b6393db3df))

## [0.25.0](https://github.com/thedavidweng/openkara/compare/v0.24.1...v0.25.0) (2026-12-16)


### Features

* **playback:** explain queued songs with a toast ([#841](https://github.com/thedavidweng/openkara/issues/841)) ([754ce93](https://github.com/thedavidweng/openkara/commit/754ce93642bd61c80ddd60e05498bf54fd3ba4d9))
* **ui,lyrics:** default-on deduplicated romanization and desktop UI/a11y polish ([#830](https://github.com/thedavidweng/openkara/issues/830)) ([9af5ba8](https://github.com/thedavidweng/openkara/commit/9af5ba8982e4786edadee107d6fdf8573a5c9820))
* **ui:** optional Tactile interface style ([#831](https://github.com/thedavidweng/openkara/issues/831)) ([4a38af9](https://github.com/thedavidweng/openkara/commit/4a38af9953947a7fe637fc9a3de8ef3dbcffb238))
* **website:** Tactile demo with posters shot at deploy ([#835](https://github.com/thedavidweng/openkara/issues/835)) ([f77f833](https://github.com/thedavidweng/openkara/commit/f77f8334d790665fb041ebb1b197afcdd838eb70))


### Bug Fixes

* closable settings and working source registry in the web demo ([#838](https://github.com/thedavidweng/openkara/issues/838)) ([8fd174b](https://github.com/thedavidweng/openkara/commit/8fd174bb16a4e5d5282657a3856cb7452cc1d414))
* **release:** use a one-time manual install for the MyGo upgrade ([#839](https://github.com/thedavidweng/openkara/issues/839)) ([2cbd791](https://github.com/thedavidweng/openkara/commit/2cbd791b3b3d810a9280908ffd6dcc920c821065))
* **remote:** drain the sync loop in Close so tests do not race TempDir cleanup ([#822](https://github.com/thedavidweng/openkara/issues/822)) ([94c3222](https://github.com/thedavidweng/openkara/commit/94c3222157dec0a9debfeaf5fd4ecb2c6acaebe8))
* **remote:** make Google Drive libraries work with existing Drive content ([#820](https://github.com/thedavidweng/openkara/issues/820)) ([7107b44](https://github.com/thedavidweng/openkara/commit/7107b44bdcc804c54398a2a89b9b465626d5fff2))
* **website:** sharp demo and posters on high-density screens ([#837](https://github.com/thedavidweng/openkara/issues/837)) ([93a2a1e](https://github.com/thedavidweng/openkara/commit/93a2a1e2e758f248c321f3808ccc739b6bbd3340))


### Performance

* **library:** batch SQLite hot paths and decompose service ([209a1db](https://github.com/thedavidweng/openkara/commit/209a1db6dee3828ff5c70a504f7cd084dfe2667f))
* **lyrics:** regex-free LYS scanner, zero-copy LRC lines, leaner TTML decode ([#825](https://github.com/thedavidweng/openkara/issues/825)) ([4e2ac23](https://github.com/thedavidweng/openkara/commit/4e2ac234385614c9655f613ff0df0c0cef4ef4d0))
* **remote,audio:** eliminate Google Drive streaming latency and mid-playback stalls ([#829](https://github.com/thedavidweng/openkara/issues/829)) ([005b280](https://github.com/thedavidweng/openkara/commit/005b280d4e501d776596b486bbd32712a64d3e40))
* **shell:** accelerate library song sorting ([673e2ce](https://github.com/thedavidweng/openkara/commit/673e2ce48804b6373384a8a054353d9064e3d105))


### Refactoring

* **sourcehost:** split runtime.go and make the redactor lock-free ([#824](https://github.com/thedavidweng/openkara/issues/824)) ([cc7bcaa](https://github.com/thedavidweng/openkara/commit/cc7bcaad666384a9dc3d6e8b050327413d56f15c))

## [0.24.1](https://github.com/thedavidweng/openkara/compare/v0.24.0...v0.24.1) (2026-12-13)


### Bug Fixes

* **ui:** polish the MyGo build after hands-on review ([#813](https://github.com/thedavidweng/openkara/issues/813)) ([87373e4](https://github.com/thedavidweng/openkara/commit/87373e44ae565a336712eff63f9cf9036f1d4a34))

## [0.24.0](https://github.com/thedavidweng/openkara/compare/v0.23.1...v0.24.0) (2026-12-13)


### ⚠ BREAKING CHANGES

* replace legacy Tauri/React stack with Go/MyGo application

### Features

* add a passive store for offscreen rendering ([0386cbc](https://github.com/thedavidweng/openkara/commit/0386cbc143d937c75b62719572acfbe10e84252e))
* add LAN phone remote server ([58b1fca](https://github.com/thedavidweng/openkara/commit/58b1fcad9353ad84a41d7e793df9f219e30f2fc5))
* add phone remote settings controls ([9b74544](https://github.com/thedavidweng/openkara/commit/9b745448c124cde98201a2f5a2a7119b1024d9bd))
* **app:** assemble support diagnostics and file logs ([8d5c513](https://github.com/thedavidweng/openkara/commit/8d5c513ea035dd841b3f9c744c4873796dab6ea3))
* **app:** persist microphone monitor settings ([dba2f5b](https://github.com/thedavidweng/openkara/commit/dba2f5b6358b977585621bc2222dd98094dc8f9d))
* **app:** wire full OpenKara Go/MyGo application and end-to-end integration tests ([89830f2](https://github.com/thedavidweng/openkara/commit/89830f286f2420e7c88755b10c601e2ae8ed5309))
* **audio:** add microphone monitor DSP ([f24a66a](https://github.com/thedavidweng/openkara/commit/f24a66ab1fd005c82c700aa81f53b0e17c331051))
* **audio:** add platform microphone streams ([9338fda](https://github.com/thedavidweng/openkara/commit/9338fda5b2cb3e1e0438abc6f2af1f2e2b0f75ef))
* **audio:** expose current peak levels ([fa52935](https://github.com/thedavidweng/openkara/commit/fa5293501d8b69cbd71e316d44c9a68ee3d6fa75))
* **audio:** project remote playback events into shell state ([7062b44](https://github.com/thedavidweng/openkara/commit/7062b44b7f2072485e44442732bb067e25d7ed46))
* **audio:** publish remote playback reconnect events ([d308ad3](https://github.com/thedavidweng/openkara/commit/d308ad3202cefbbc0c15ed10616fed84bcae3cb0))
* **audio:** route yt: queue items through the video transport ([42c1771](https://github.com/thedavidweng/openkara/commit/42c1771b2424de2307bf98f7b84ccf1ea1f9ff7e))
* **audio:** support dynamic multitrack previews ([2f7531f](https://github.com/thedavidweng/openkara/commit/2f7531fe8ccf0260e3940ec9595f42dd8787ca93))
* **build:** declare macOS microphone usage ([b989227](https://github.com/thedavidweng/openkara/commit/b989227ca9ed8e18d58f83d9414cd7e53cf5789f))
* **catalog:** find and remember playable matches ([a09d8f0](https://github.com/thedavidweng/openkara/commit/a09d8f01c9ee7971e5212fcf852f70e1a3e1cca4))
* encode live AirPlay HLS with AVFoundation ([1159f29](https://github.com/thedavidweng/openkara/commit/1159f299caf1e905cb953a69f5f85f43127b5c3d))
* expose queue actions on streaming track rows ([9716cfc](https://github.com/thedavidweng/openkara/commit/9716cfc47b7689aa3e68ffdb9e0cf52256dd1332))
* **go:** implement Go backend services for library, audio, separator, lyrics, catalog, and remote sync ([195b940](https://github.com/thedavidweng/openkara/commit/195b9408975552f585472365b81abe3e58f8f618))
* **go:** scaffold Go/MyGo module, domain models, config, events, i18n, and service contracts ([9f12b47](https://github.com/thedavidweng/openkara/commit/9f12b4799011c20e92830128ce5566035354427a))
* **i18n:** add main-window copy ([6c0acb2](https://github.com/thedavidweng/openkara/commit/6c0acb28d95fb7e2264b921928ba073c29ba9888))
* **i18n:** add redesigned settings strings ([7767dfc](https://github.com/thedavidweng/openkara/commit/7767dfcce6cec126336a40f70daebbb190222a56))
* **i18n:** route main-window strings through catalogs ([c7eacd8](https://github.com/thedavidweng/openkara/commit/c7eacd8d85e38e04976cb91139dead98fe421966))
* **library:** add synced-folder libraries and iCloud Drive entry ([df696c5](https://github.com/thedavidweng/openkara/commit/df696c51e4d1a0113fc666b9914d79738ec84255))
* **library:** clean up missing database entries ([0df9750](https://github.com/thedavidweng/openkara/commit/0df9750fb138542d310fa3bc433b965a0c7f22d8))
* **library:** inspect import candidates before pairing decisions ([15e41d5](https://github.com/thedavidweng/openkara/commit/15e41d50e68d813a96935a7339211901839ff7ad))
* **library:** resolve song and stem reveal targets ([aff95f7](https://github.com/thedavidweng/openkara/commit/aff95f7e9d1c0e5e2027346a81875e73b025565c))
* **library:** reveal the alphabet rail only while scrolling or hovered ([4e7386f](https://github.com/thedavidweng/openkara/commit/4e7386f9e74d0b80fbd752e2cc4cac24fceb9864))
* **lyrics:** embed lyric-romanizer engine via moejs ([2202040](https://github.com/thedavidweng/openkara/commit/2202040221a4c7e96c687e83736249330afe7e47))
* **lyrics:** expose batch and embedded import operations ([40d35db](https://github.com/thedavidweng/openkara/commit/40d35dbca419212effd81792b4473c2904a93048))
* **lyrics:** fetch streaming preview lyrics ([5b0fcb4](https://github.com/thedavidweng/openkara/commit/5b0fcb4444075c08caf5e5f480b8b9d368077f56))
* **lyrics:** generate romanization for non-Latin lines ([fe13478](https://github.com/thedavidweng/openkara/commit/fe134785bba85e1a445fa83b61e03600c8bb3a03))
* **lyrics:** port word roman distribution logic ([58d4add](https://github.com/thedavidweng/openkara/commit/58d4add3cd46a6617459382882d2893bd4c32f85))
* **lyrics:** stack per-word romans under centered words ([b2570cf](https://github.com/thedavidweng/openkara/commit/b2570cf1ef7e16a62613650a719a16482fa39717))
* **model:** add video-source queue identity and media state ([29aecaa](https://github.com/thedavidweng/openkara/commit/29aecaad0cba4459b7b0398b6a6bb595fe8e7940))
* mount the native AirPlay route picker ([513cc66](https://github.com/thedavidweng/openkara/commit/513cc66fa32cacf6b972df3e3545d8b552ff7f11))
* queue PCM for AirPlay encoding ([67c9bc4](https://github.com/thedavidweng/openkara/commit/67c9bc40bd87dc5188fdb2d019b870843bbe2175))
* queue streaming previews in the audio engine ([22da5fb](https://github.com/thedavidweng/openkara/commit/22da5fba660377b9e872c47552353134bda644bb))
* **remote:** expose upload status updates to the shell ([eb9f6f8](https://github.com/thedavidweng/openkara/commit/eb9f6f894a5a6d7b331779262a1c0d4cef2b03d9))
* **remote:** project per-song upload status ([e30114d](https://github.com/thedavidweng/openkara/commit/e30114d36fa0dfaa4cbcbdc28e65a4d77d5a02a0))
* **remote:** support repository lifecycle operations ([d12798c](https://github.com/thedavidweng/openkara/commit/d12798ca45340c829d4c3ace1b3e1c8a6ada885b))
* render the audience stage offscreen for AirPlay ([4de433a](https://github.com/thedavidweng/openkara/commit/4de433ad037c627b657a3cbaebca287215df4726))
* **separator:** apply runtime update policy in the background ([41ce8ca](https://github.com/thedavidweng/openkara/commit/41ce8caafdff572b2bba0d8c382c3c871b189638))
* **separator:** bootstrap a missing model in the background ([c4dbc11](https://github.com/thedavidweng/openkara/commit/c4dbc1147fcfb1c4bd4b5edf6f3e2c5deb896f9b))
* **separator:** expose runtime maintenance controls ([c563f0d](https://github.com/thedavidweng/openkara/commit/c563f0dd09c13ceda99186f5cafe86b2f26871b9))
* **separator:** support ONNX Runtime artifact contracts ([6664e54](https://github.com/thedavidweng/openkara/commit/6664e544283578fd7603318596fa433aefee5f5a))
* **settings:** add microphone monitoring controls ([1659488](https://github.com/thedavidweng/openkara/commit/16594887b0cbe8138cf19d1406d2defbd1ae57f3))
* **settings:** host settings in a separate native window ([4fe67b8](https://github.com/thedavidweng/openkara/commit/4fe67b80b0543bd4ce21466080c7d49761608b4b))
* **shell:** redesign sidebar and window chrome ([b9fb5ae](https://github.com/thedavidweng/openkara/commit/b9fb5ae71b4ec7dc05be6c0651b922e9a8d6692c))
* **sourcehost:** control installs and pinned versions ([d61d436](https://github.com/thedavidweng/openkara/commit/d61d4360497fb9ea6984582f5e77459bdbb1b604))
* **sourcehost:** relocate streaming sources for iCloud ([1801990](https://github.com/thedavidweng/openkara/commit/18019901629e20e2966c93e2619c8d9a2319f5b5))
* stabilize AirPlay stream generations ([007e628](https://github.com/thedavidweng/openkara/commit/007e62833a711bf29bf0dd8c8e0927111c24fa8d))
* **stage:** redesign playback queue and lyrics controls ([be9b2ad](https://github.com/thedavidweng/openkara/commit/be9b2adef37d67b579fb9b737fe773a219ec19cf))
* support external microphone monitor input ([7569a2c](https://github.com/thedavidweng/openkara/commit/7569a2caeaf50b4ed157d942202e4aa844f7b02d))
* **ui:** add reactive MyGo UI state store, theme tokens, and shared component kit ([a5057f5](https://github.com/thedavidweng/openkara/commit/a5057f5c2cf32068d0993bcb57961f0f0e58cb55))
* **ui:** add synced-folder and iCloud library controls ([612591a](https://github.com/thedavidweng/openkara/commit/612591a4aa12b963d36c07fb2433b0bda68fe14f))
* **ui:** implement MyGo native UI screens, lyrics stage, multi-window audience, streaming, and settings ([9468278](https://github.com/thedavidweng/openkara/commit/946827898c91a52214666fcf91907381595d0463))
* **ui:** return to lyrics from now playing ([cb2d6aa](https://github.com/thedavidweng/openkara/commit/cb2d6aaafecb41b6bbcb7dab04dfe012b68f3e9d))
* **video:** drive a YouTube watch page as a playback transport ([ca87b33](https://github.com/thedavidweng/openkara/commit/ca87b33e283287fb1a7a51c24f2094fa465184a3))
* **website:** auto-start the app demo on scroll and drop YouTube links ([9acf85b](https://github.com/thedavidweng/openkara/commit/9acf85ba00501e53cb8861eab8cf8dfa9705b263))
* **windows:** play queued YouTube videos through the watch webview ([8a4ff59](https://github.com/thedavidweng/openkara/commit/8a4ff59d54f75c193ae25a306c00a14804e952cc))


### Bug Fixes

* accept stream identities in existing queue operations ([db919a0](https://github.com/thedavidweng/openkara/commit/db919a0b6a2fd029259be5e48269853d253769ac))
* **audience:** match lyrics typography and paging ([209b1df](https://github.com/thedavidweng/openkara/commit/209b1df603d7777e751a7297c855687fae5b22ef))
* **audience:** support volume arrow keys ([31e5994](https://github.com/thedavidweng/openkara/commit/31e599499adeb6741a6ca84b638550aa793799b0))
* **audio:** align pitch and tempo limits ([4684770](https://github.com/thedavidweng/openkara/commit/4684770fc8d3ed7a0c55f436d1896ee37a2a7efc))
* **banners:** announce catalog upgrade requirements as alerts ([50ec5d9](https://github.com/thedavidweng/openkara/commit/50ec5d9865dfe260ab4fdd68eeda3886efcd0a6c))
* **banners:** expose bootstrap states to assistive technology ([47dcb81](https://github.com/thedavidweng/openkara/commit/47dcb81a40facb8d45ebf78328727f8ce13ec868))
* **banners:** mark failure states as alerts ([2c980f5](https://github.com/thedavidweng/openkara/commit/2c980f5273f3eaf2f5f2ef94a892ebe6485479ba))
* **bootstrap:** restore startup model and runtime states ([c9afc51](https://github.com/thedavidweng/openkara/commit/c9afc51645e78bd9750e477fe6ab8097d46d9132))
* **bootstrap:** show model and runtime banners together ([543dd92](https://github.com/thedavidweng/openkara/commit/543dd924cde25ca7eb595ff3cd22066c80e80606))
* **cache:** preserve indexed song search and library APIs ([f839bd0](https://github.com/thedavidweng/openkara/commit/f839bd08c5ec3324aa0776e425da50eb8f0972f2))
* **cache:** preserve rotation mode default ([1221a7b](https://github.com/thedavidweng/openkara/commit/1221a7bb2e91ac6faf4583c7037d3a4adf2a016b))
* **catalog:** accept shorts and live YouTube URLs ([340f760](https://github.com/thedavidweng/openkara/commit/340f760440d089656e3a071202cbd117e3879fa3))
* choose the correct startup library view ([51142a7](https://github.com/thedavidweng/openkara/commit/51142a7a0108ec3b06cdaa09b47e4d66417f7555))
* close backend, audio, separator, catalog, remote, and UI wiring parity gaps ([6845d8d](https://github.com/thedavidweng/openkara/commit/6845d8d5db9e1524e0ef4782f44a9750e665819c))
* correct audience and line-timed lyrics rendering ([1395aa3](https://github.com/thedavidweng/openkara/commit/1395aa3febd61337e10123ebd719f30bea640abd))
* **credentials:** keep macOS secrets out of process arguments ([f5610e5](https://github.com/thedavidweng/openkara/commit/f5610e574f90b5146840f239efa793793f81abe1))
* **debug:** copy full diagnostics from the help menu ([98f7d35](https://github.com/thedavidweng/openkara/commit/98f7d354c75abe874e00ea53b3444af7866dde5d))
* **debug:** keep copied diagnostics localization-safe ([11568e0](https://github.com/thedavidweng/openkara/commit/11568e001484165d57f943368d718003c79b4ee1))
* **deep-links:** bound cold-start registry links ([8bc1150](https://github.com/thedavidweng/openkara/commit/8bc1150a7602534769bd3a118cb9471eabe4c5f8))
* **deep-links:** show invalid registry links inline ([1756da3](https://github.com/thedavidweng/openkara/commit/1756da33c84648f823c9e4028ac2d92668365b9b))
* **deep-links:** validate registry links strictly ([d64ddf6](https://github.com/thedavidweng/openkara/commit/d64ddf6279caa6a985c5c914d9e84911a1d862d9))
* **deps:** align the vite alias with vite-plus 1.9.0 ([#818](https://github.com/thedavidweng/openkara/issues/818)) ([0e0805f](https://github.com/thedavidweng/openkara/commit/0e0805f429794416dacccff4e3195c4d57ee7c78))
* **diagnostics:** persist and report diagnostic logs ([beac7b1](https://github.com/thedavidweng/openkara/commit/beac7b1ce6b9de21d21d3b2a19afe0d6e41c8641))
* **errors:** add recoverable root error boundary ([5d85dc3](https://github.com/thedavidweng/openkara/commit/5d85dc358bb689af432eb76379c779e85941ad87))
* **errors:** offer retry and diagnostics from error toasts ([0c473ef](https://github.com/thedavidweng/openkara/commit/0c473efc16eecd7c2032c617fd8e0df296b64486))
* **files:** open media files from the operating system ([49ab160](https://github.com/thedavidweng/openkara/commit/49ab160b364bad97dce560c5027ff0d8cb0ea418))
* hide library chrome during setup ([9ac638f](https://github.com/thedavidweng/openkara/commit/9ac638f20a9a7ac2b5151ffdd14a9fd149461ddd))
* **i18n:** complete locale catalogs ([d3d2304](https://github.com/thedavidweng/openkara/commit/d3d230425aca058d679bf9d889992801f391bc08))
* **i18n:** complete traditional chinese parity copy ([4b38176](https://github.com/thedavidweng/openkara/commit/4b381760e28cf08480dc66402ef2dc3018438654))
* **i18n:** polish chinese parity copy ([1405446](https://github.com/thedavidweng/openkara/commit/1405446dfa22e3d83275e0a0a100c1b642f22672))
* **i18n:** translate sidebar, queue and lyrics chrome strings ([1f6e609](https://github.com/thedavidweng/openkara/commit/1f6e609851cb3e88d7f9c179977634af0fe41579))
* **import:** confirm native file picker imports ([cc160d9](https://github.com/thedavidweng/openkara/commit/cc160d99cca09f7b91f4f21af124fba68d008a8f))
* keep AirPlay audio continuous ([2331c98](https://github.com/thedavidweng/openkara/commit/2331c982aadbc3aae47dd34d88f6f50affafa829))
* keep centered lyrics at the optical center ([886fd0a](https://github.com/thedavidweng/openkara/commit/886fd0abfd76085a42338f0a25540894fd72bc9e))
* keep composite translations reactive ([f818f1d](https://github.com/thedavidweng/openkara/commit/f818f1de81c3861b8439bec0583a5f482f24ca14))
* keep integrity counts locale-neutral ([5ac0d49](https://github.com/thedavidweng/openkara/commit/5ac0d494855097d9b4b0992875876f46a22dd476))
* keep offscreen rendering free of invariant warnings ([da8afc7](https://github.com/thedavidweng/openkara/commit/da8afc763a1ac2f07155e471afd41101b0fa6a90))
* keep rotating logs and close files tests leave open on Windows ([908f627](https://github.com/thedavidweng/openkara/commit/908f62780e4cde8ef83fa4c5c1d6bc3bb58a397f))
* keep stream previews out of CDG probing ([0785814](https://github.com/thedavidweng/openkara/commit/078581408177892093d5dcf64240042088f88db2))
* keep streaming queue action visibility reactive ([0f54c44](https://github.com/thedavidweng/openkara/commit/0f54c4480a2c7d378a0f8deb0ebd7ac04b5e836d))
* keep toast container free of hard-coded copy ([90408b4](https://github.com/thedavidweng/openkara/commit/90408b4719cac52ed97c67b9a72fc923e1645a3d))
* **library:** add remote repository reauthorization ([9984fc3](https://github.com/thedavidweng/openkara/commit/9984fc33ce2dccb2921769529263ce0d62127abe))
* **library:** complete playlist rotation backend operations ([5d8dd7b](https://github.com/thedavidweng/openkara/commit/5d8dd7b2c31127af37f02b191fb95bc197f9a351))
* **library:** make missing-library recovery actionable ([0350fbf](https://github.com/thedavidweng/openkara/commit/0350fbf94c1b34e89b8f556625bfd2d9373943c9))
* **library:** port library, import, playlist and settings parity with main ([48e76d5](https://github.com/thedavidweng/openkara/commit/48e76d5e8cf0d8d5963e51e96f7778461484556c))
* **library:** preserve low-allocation wav probing ([fa57047](https://github.com/thedavidweng/openkara/commit/fa57047f5615bf0bf5a3095fbad62ea5630b0d9f))
* **library:** recover from missing libraries without errors ([518eda6](https://github.com/thedavidweng/openkara/commit/518eda65930753ada723247c51d8e932b366fb61))
* **library:** refuse symlinked managed assets during cleanup ([05270af](https://github.com/thedavidweng/openkara/commit/05270afabb6537489485a778dbce14aa0cc7a96d))
* **library:** support remote disconnect and deletion ([5315efe](https://github.com/thedavidweng/openkara/commit/5315efe14c3b148ea0e20dae3cce6c9b03d5f3a5))
* localize controls and expose stem separation ([303f44b](https://github.com/thedavidweng/openkara/commit/303f44b709d95657b1fd3322913faaddb703b43e))
* **lyrics:** align per-word romans in centered lyrics ([002ad7f](https://github.com/thedavidweng/openkara/commit/002ad7ff7e2b53a974aed61796cc307b3377a3e5))
* **lyrics:** hide redundant latin romanization ([9e8dbc2](https://github.com/thedavidweng/openkara/commit/9e8dbc2261bf6545db2419412ca1829f954c9381))
* **lyrics:** keep plain lyrics unpaged on stage ([b224bc0](https://github.com/thedavidweng/openkara/commit/b224bc0f688644d15a087f56fa1296d315961240))
* **lyrics:** lift companion romanization rows ([9fb852c](https://github.com/thedavidweng/openkara/commit/9fb852c5726d5d8f96d4bd2250f46adc3d07698c))
* **lyrics:** page audience plain text by measured line heights ([c8470f5](https://github.com/thedavidweng/openkara/commit/c8470f56bce1c9c29e70bd18e6adb5cce4c534ce))
* **lyrics:** refresh romanization after language edits ([71db2f2](https://github.com/thedavidweng/openkara/commit/71db2f24bedc411874da2a8e4bd65fb403188bcb))
* **lyrics:** require exact metadata matches online ([4114b7c](https://github.com/thedavidweng/openkara/commit/4114b7cbd99890f0ea2ac6fb9820c5f2276e8568))
* **lyrics:** restore import and cache maintenance operations ([2aaeaf1](https://github.com/thedavidweng/openkara/commit/2aaeaf114e41211fb31404cfc533ed7433db450d))
* match stream queue identity encoding to playback contract ([a802a8b](https://github.com/thedavidweng/openkara/commit/a802a8b592ee78eb81520f1ba48ee241d30a82de))
* **onboarding:** offer distinct local and remote setup paths ([056e81e](https://github.com/thedavidweng/openkara/commit/056e81eda727052f4945eca2291aa88cb65d8ea7))
* **onboarding:** redesign setup screens and keep banners off the title bar ([7050f80](https://github.com/thedavidweng/openkara/commit/7050f80ee3b128c304f7dd8092bb998fd35302da))
* **phone:** show the full language picker label ([9652831](https://github.com/thedavidweng/openkara/commit/9652831220f1bc0e793e9938b655ab823edbdee5))
* play synced folder media in place ([7d26684](https://github.com/thedavidweng/openkara/commit/7d2668450cf4a4b1e4e917f5423b446cfca92561))
* **playback:** match play and history semantics ([4350584](https://github.com/thedavidweng/openkara/commit/4350584eb49e45a78de17f2225c0e622a6b4d1ab))
* **playback:** publish system Now Playing metadata ([eeb0968](https://github.com/thedavidweng/openkara/commit/eeb09684a617e84fc1e59efa8fb3b333b3ad52ad))
* **playback:** restore pre-mute volume ([b55f3fe](https://github.com/thedavidweng/openkara/commit/b55f3fe73c8a94c8d5cad0e9e7c55004a2424413))
* **playback:** reuse in-flight stream preloads ([0de9a64](https://github.com/thedavidweng/openkara/commit/0de9a6471272a0b9fe6bb54fba798d827204c827))
* **playback:** start queued songs and rewind previous ([9dbc3af](https://github.com/thedavidweng/openkara/commit/9dbc3af6f4c64807d0a8e02c52cd2879a73a741e))
* **playback:** start queued tracks and localize transport errors ([0dc416f](https://github.com/thedavidweng/openkara/commit/0dc416fe60c80dd30a2c9e691c00c97acf405753))
* **playback:** start volume at an audible level ([d10619a](https://github.com/thedavidweng/openkara/commit/d10619ac5e9e9a6b7819fb032b8598e15dbc2300))
* preserve repeated stream selections and now-playing metadata ([e6460e9](https://github.com/thedavidweng/openkara/commit/e6460e943afc2c59fb68aec96298477f00b4ec4b))
* **queue:** assign singers to live queue entries ([ea52435](https://github.com/thedavidweng/openkara/commit/ea52435107aae438532f48838dbd5ca91ca48741))
* **queue:** deduplicate library add-to-queue ([89bd056](https://github.com/thedavidweng/openkara/commit/89bd056d200926fdfb758ba554f8e615c11f7f9a))
* read AVPlayer external playback correctly ([9fca89c](https://github.com/thedavidweng/openkara/commit/9fca89c8ed84ece04e780c495f04802d43c8990d))
* read complete streaming decoder chunks ([0967636](https://github.com/thedavidweng/openkara/commit/0967636f2894bcc0179c01901bb554cd32dc9c84))
* refresh expired stream descriptors once per playback attempt ([926224d](https://github.com/thedavidweng/openkara/commit/926224d5871b4d1580f4073a14656d2bf0abfc55))
* relocalize plain translated strings in place ([47c9845](https://github.com/thedavidweng/openkara/commit/47c9845d6dee55f5d70c6a900fbd064ca3a4d612))
* **remote:** correct snapshot publication and adoption ([ebfd55d](https://github.com/thedavidweng/openkara/commit/ebfd55dc6368e4111ea117a6c6b3740d572ebdb0))
* **remote:** mirror cloud media without a duplicate working copy ([535b135](https://github.com/thedavidweng/openkara/commit/535b13548b74ba9327a699f66d69661f0a4a7f6b))
* **remote:** protect unpushed Tauri outbox edits ([faabc30](https://github.com/thedavidweng/openkara/commit/faabc30fc226616e853840b1a36136997b65ea7f))
* **remote:** resolve stored media paths for cloud playback ([0ed4674](https://github.com/thedavidweng/openkara/commit/0ed4674c9282064aff250e9f390811c11ac1eee0))
* **remote:** reuse Tauri cached working copies ([5bd851b](https://github.com/thedavidweng/openkara/commit/5bd851b9742394eb7bac016760b84b1a31c3b34b))
* **remote:** unregister cloud libraries cleanly ([c59262f](https://github.com/thedavidweng/openkara/commit/c59262f5205633ff66beafeae1dd799acefd61dd))
* render calm playback messages as dismissible toasts ([c884491](https://github.com/thedavidweng/openkara/commit/c8844910840a651a585c2bdac315f43d5b2a0f02))
* respect reactive ownership in settings and windows ([e333c49](https://github.com/thedavidweng/openkara/commit/e333c4944d60709c8cf98901bc2d53ca6407de31))
* rewrite copy without em dashes ([51b044f](https://github.com/thedavidweng/openkara/commit/51b044fc2a360d22959ecee2f3fd55689eb7c6eb))
* **rotation:** keep controls and engine in sync ([669314d](https://github.com/thedavidweng/openkara/commit/669314dc9acb5a1a6c7ab56b1ed4a1c6141d70a7))
* **rotation:** sync persisted singer rotation ([ab3c2d5](https://github.com/thedavidweng/openkara/commit/ab3c2d5cd2043d1f9896ce2b77f032fd4d3186c4))
* **runtime:** expose install probe and activation states ([c707a19](https://github.com/thedavidweng/openkara/commit/c707a1935470f9f58a59db4a8c2a27e898f5d93c))
* **runtime:** probe newly installed runtimes before ready ([7d0ddea](https://github.com/thedavidweng/openkara/commit/7d0ddeae51e61385b254a0b1f0380997685b859d))
* **runtime:** restore update policy and catalog upgrade flow ([dd81a4b](https://github.com/thedavidweng/openkara/commit/dd81a4b08a09f252af1702fad5003b89b4f250ee))
* **runtime:** stage and activate runtime candidates safely ([2b439eb](https://github.com/thedavidweng/openkara/commit/2b439eb192cef95fd8e64853e91aa715152e4042))
* **separation:** block stem jobs while the model prepares ([b9f55f3](https://github.com/thedavidweng/openkara/commit/b9f55f39c1f72d8ee4915c28f2c6903fb14f5358))
* **separator:** copy ONNX strings before native memory is released ([56985d2](https://github.com/thedavidweng/openkara/commit/56985d2ed04632540a72e6616db5105071de9611))
* **separator:** keep copy tensor slices alive ([075ed50](https://github.com/thedavidweng/openkara/commit/075ed508077a93851bf7b2a45ad0331bef8ea171))
* **separator:** match catalog artifact selection rules ([d6ba153](https://github.com/thedavidweng/openkara/commit/d6ba15335b8e54130da77f90af3d4faedc15ce1d))
* **separator:** preallocate ONNX output tensors ([2cc53d4](https://github.com/thedavidweng/openkara/commit/2cc53d45cc2bbdcf0890545e59dbb4ca6400067e))
* **separator:** preserve the WebGPU device across sessions ([03d0bf2](https://github.com/thedavidweng/openkara/commit/03d0bf258cd32875444b178b9e0bd07a8bfba8f7))
* **separator:** restore stem cache and maintenance parity ([363927c](https://github.com/thedavidweng/openkara/commit/363927cdb825557310094c7da56e08094d3b5d24))
* **separator:** restore synchronized ONNX output copies ([111d29a](https://github.com/thedavidweng/openkara/commit/111d29ad2801865b608c70cc6d4681ae8f894926))
* **separator:** show why the execution provider fell back ([d78c534](https://github.com/thedavidweng/openkara/commit/d78c534868256358bde9e578667f06ce570fb2fb))
* **separator:** write stems as Ogg Vorbis ([996a14c](https://github.com/thedavidweng/openkara/commit/996a14c8e11d8b3ddb355b4a18df7ef4db1f8bb2))
* **settings:** apply separation preferences immediately ([d6baacb](https://github.com/thedavidweng/openkara/commit/d6baacb60a838e8f720546625e51c60fea9e088a))
* **settings:** close the settings window with Escape ([9db56c2](https://github.com/thedavidweng/openkara/commit/9db56c2113784e267364301601d438dc6a7a8083))
* **settings:** disable playback sliders until enabled ([c752756](https://github.com/thedavidweng/openkara/commit/c7527561e9ce153c965159a699b71f87384985cd))
* **settings:** expose remote library refresh ([c8a1489](https://github.com/thedavidweng/openkara/commit/c8a14892904d5497080095de0b6b363fbe06f15a))
* **settings:** follow system appearance immediately ([4b9815c](https://github.com/thedavidweng/openkara/commit/4b9815c467d73c2fa5e0681c39f51324f94edd18))
* **settings:** gate model controls on runtime readiness ([90b010e](https://github.com/thedavidweng/openkara/commit/90b010eb89b12d5b7a03ee3516486e7a45e6cf8d))
* **settings:** hide unavailable danger-zone deletions ([439f62b](https://github.com/thedavidweng/openkara/commit/439f62beb64c261beb491f122bb75b0022ef2424))
* **settings:** include versioned runtime diagnostics ([705641f](https://github.com/thedavidweng/openkara/commit/705641f346bd3d6cbe6c761d526c7eaa52427a42))
* **settings:** keep model controls within settings width ([e7b2cbe](https://github.com/thedavidweng/openkara/commit/e7b2cbe7dac2e0b7c7be52224d58bd3ae61c3e4f))
* **settings:** keep row descriptions readable ([daa3258](https://github.com/thedavidweng/openkara/commit/daa325829cddddb74719104a0418ff0255004d0b))
* **settings:** keep stem controls within settings width ([fd6a5e9](https://github.com/thedavidweng/openkara/commit/fd6a5e98c9699a3438cb3d948a29520999a2e00a))
* **settings:** let setting descriptions use the row width ([98635aa](https://github.com/thedavidweng/openkara/commit/98635aa7c9eb841e768180cf8d3967a94a0ab1da))
* **settings:** load and refresh Discover correctly ([654a8da](https://github.com/thedavidweng/openkara/commit/654a8da29fcc83f3f467102c30597f5c1dd6d80f))
* **settings:** require typed confirmation before deleting libraries ([cff8200](https://github.com/thedavidweng/openkara/commit/cff8200882bbbcd08ea9476fb632b1bd326f6d8e))
* **settings:** restart the app when a runtime candidate is ready ([8e1b107](https://github.com/thedavidweng/openkara/commit/8e1b1077aa8a0e48e89dbf96e5f556e6af0cb642))
* **settings:** restore diagnostic about details ([e3dbdae](https://github.com/thedavidweng/openkara/commit/e3dbdaee52e429ce2d57f90d8c99b86b1c4df45c))
* **settings:** restore model deletion maintenance ([30bf501](https://github.com/thedavidweng/openkara/commit/30bf501dfcd421b6808c7de52e510684f33757f6))
* **settings:** restore preference and retry controls ([a2d92d0](https://github.com/thedavidweng/openkara/commit/a2d92d0a063ea3bf3a989841194a37d5429bfe85))
* **shell:** expose settings from the toolbar ([f7b3c24](https://github.com/thedavidweng/openkara/commit/f7b3c24696285800fdb4b10c46188567c51ce626))
* **shell:** localize library terminology ([3a54831](https://github.com/thedavidweng/openkara/commit/3a54831742bad5d85c3a1c61854d4cb96f11001c))
* **shortcuts:** follow YouTube source enablement ([d0fbc0b](https://github.com/thedavidweng/openkara/commit/d0fbc0bdb36b93ca48d4c02a268e8e0d106bb949))
* **shortcuts:** match playback and audience key behavior ([b5e7222](https://github.com/thedavidweng/openkara/commit/b5e722264de6dcdb779795abbf595bced89cfa70))
* **shortcuts:** skip separation for non-separable songs ([4043ad6](https://github.com/thedavidweng/openkara/commit/4043ad63537795e89557ce7a1a5071fc3b4d1017))
* **shortcuts:** yield command keys while typing ([ce4e70a](https://github.com/thedavidweng/openkara/commit/ce4e70a2499cb07a986d48b5fc451736d869ab42))
* skip library waveform lookups for stream previews ([7c115c4](https://github.com/thedavidweng/openkara/commit/7c115c4c9ed61e982c03c4525783ae039153d346))
* **sourcehost:** achieve full Protocol 2.3 async promise, sandbox, and network isolation parity ([b38d77f](https://github.com/thedavidweng/openkara/commit/b38d77f7eda755fa639864e4e3caa5e3c84045ce))
* **stage:** adapt playback bar at narrow widths ([8e64fd4](https://github.com/thedavidweng/openkara/commit/8e64fd4a9e72a596a948756f8e8ab63505d1ec71))
* **stage:** localize stem mute labels ([5e3c88d](https://github.com/thedavidweng/openkara/commit/5e3c88dcf644d991c0de3a683857eff5d0cb5ba0))
* **state:** derive current song from playback snapshots ([7eb2bd3](https://github.com/thedavidweng/openkara/commit/7eb2bd3eb0caaf7edfeb3ff50801af68af34c5a2))
* **streaming:** carry over Tauri source installs ([10999d6](https://github.com/thedavidweng/openkara/commit/10999d624ce8b822b2f76e673ebfe9ffe1e4d6ac))
* **streaming:** expose row preview actions ([0ce2b80](https://github.com/thedavidweng/openkara/commit/0ce2b80529193c79c608f716091be74ebfb1658b))
* **streaming:** follow reactive ownership rules ([6351e07](https://github.com/thedavidweng/openkara/commit/6351e072e908fe58231cd1da71792be1ff581091))
* **streaming:** log source failure details ([57368e1](https://github.com/thedavidweng/openkara/commit/57368e17b497bcf1192446fb7d0b68c49a5b0426))
* **streaming:** migrate entries-shaped Tauri credentials ([14f7141](https://github.com/thedavidweng/openkara/commit/14f71410f7e70f79f19b5cc0b59e5c671225a5d3))
* **streaming:** migrate Tauri source credentials ([133390d](https://github.com/thedavidweng/openkara/commit/133390d97463907891a7cd7457ff0dec55533eae))
* **streaming:** renew expired web sign-in challenges ([19acd7f](https://github.com/thedavidweng/openkara/commit/19acd7f5baa4c012ee22adf35691c026a6d072e1))
* sync streaming search input without reactive writes ([9c1d71b](https://github.com/thedavidweng/openkara/commit/9c1d71bd875cc4ff9a4b423b7862a482da772b02))
* synchronize locale across native chrome ([5cdb4bc](https://github.com/thedavidweng/openkara/commit/5cdb4bc73818776cafcf30426a93963388a1753f))
* **tests:** drain playback dispatches on the test goroutine ([9e31121](https://github.com/thedavidweng/openkara/commit/9e31121a620a9dcb94598403a57b53545025b19e))
* **ui,app:** close Cua A/B visual parity gaps and optimize cold launch ([bf7c8c9](https://github.com/thedavidweng/openkara/commit/bf7c8c90081d3242730ffec0f0138e7976b32015))
* **ui:** align app data dir, config schema, and design tokens 1:1 with OpenKara ([c3cc1c7](https://github.com/thedavidweng/openkara/commit/c3cc1c74e81c112ae1d393a4d3f370f69320b2d2))
* **ui:** align AppLayout geometry, context menus, and macOS menu bar 1:1 with Tauri ([0d4cb79](https://github.com/thedavidweng/openkara/commit/0d4cb799b0d06be300961ede0f0fce1ffd590816))
* **ui:** apply review copy and enable update checks ([bc81e9e](https://github.com/thedavidweng/openkara/commit/bc81e9ebb6356f056b8accccf055ded8cdbf58b1))
* **ui:** drop banner color bars and sidebar row outlines to match main ([9de844b](https://github.com/thedavidweng/openkara/commit/9de844bbd09bc33183c1f7836bd0483bccbce04a))
* **ui:** match OpenKara 1:1 layout, chrome, lyrics stage, playback bar, and settings ([affec24](https://github.com/thedavidweng/openkara/commit/affec24ffbe0dba609dd8853c54bd45184cb594c))
* **ui:** remove unused banner state ([84e5be7](https://github.com/thedavidweng/openkara/commit/84e5be73b8feb832186617b47d81be86c76343e3))
* **ui:** resolve visual polish defects and legacy streaming-source migration compatibility ([44f523e](https://github.com/thedavidweng/openkara/commit/44f523e89fa2817c4541a346f5b0707f8cdea8a5))
* **ui:** use plain language in user copy ([2bc28c1](https://github.com/thedavidweng/openkara/commit/2bc28c1f36b50398b6a38ab871f54c262cbc1b9f))
* **website:** remove implementation-focused landing copy ([07c62a0](https://github.com/thedavidweng/openkara/commit/07c62a04eddb1fa7256d8e7bda48403f412a7077))
* **window:** do not restore fullscreen across launches ([cc7b87b](https://github.com/thedavidweng/openkara/commit/cc7b87b7b9c921c52a929d2b0af9ce235545ea9a))
* **windows:** preserve audience transport shortcuts ([b4bcc23](https://github.com/thedavidweng/openkara/commit/b4bcc233c626129783e26d30caecc6bc016dcdbb))
* **windows:** tighten streaming selection and monitor picker behavior ([f79c31b](https://github.com/thedavidweng/openkara/commit/f79c31b12f104ad51e571fcec8cdb08cff9fe0d8))
* **windows:** wake audience controls from child pointer movement ([f7873f8](https://github.com/thedavidweng/openkara/commit/f7873f859c4562df3faa2e2118c100897364e8cd))


### Performance

* **audio:** stream multi-stem playback, zero-alloc mixer, polyphase sinc, and fast DSP ([512c621](https://github.com/thedavidweng/openkara/commit/512c621db30f7be1cd5db3f5659c3589fadcef8b))
* **library,cache:** WAL SQLite fast-open, parallel batched import, and ImageIO artwork ([dbca67a](https://github.com/thedavidweng/openkara/commit/dbca67a8f4fdbc57c62c06a32c1d76a7f0bffdae))
* **separator:** accelerate STFT/ISTFT with vDSP, NEON, radix-4 fallback, and parallel stems ([adbbf07](https://github.com/thedavidweng/openkara/commit/adbbf07eae8c8465bb3aa4dbb4c26f7cbab48b8b))
* **separator:** overlap inference and composition ([f7d38a7](https://github.com/thedavidweng/openkara/commit/f7d38a7f60579984e8b1782bf694dee2b5eb8f87))
* **ui:** isolate playback position ticks, cache karaoke word sweep, and slim UI layers ([9ef4266](https://github.com/thedavidweng/openkara/commit/9ef4266d1798918de4b9a572ac4fb0671976da73))


### Refactoring

* **airplay:** remove unused audience bridge plumbing ([3cbfea3](https://github.com/thedavidweng/openkara/commit/3cbfea3cf4ebeaf57a09342ab90ae9a32a9ee666))
* **app,events:** wire concrete services and typed hooks ([967f2ef](https://github.com/thedavidweng/openkara/commit/967f2ef4d03eb4735d92b12acfeb6dcdbbff047a))
* **app,library:** delete deferred service proxies and switch song lookup to O(1) ([22a93eb](https://github.com/thedavidweng/openkara/commit/22a93eb8a57e7d1c9df5cf769b3236aeda1321ec))
* **app:** remove dead service wiring ([3a51646](https://github.com/thedavidweng/openkara/commit/3a5164689be42bc6621685331f4a3af2756f767d))
* **audio:** collapse stem metadata and queue forwarding ([0ee1e8c](https://github.com/thedavidweng/openkara/commit/0ee1e8c77a17de9dff4e369dc07886a6572b3590))
* **audio:** drop dead stem channel helper ([7b88434](https://github.com/thedavidweng/openkara/commit/7b88434a130c468e12e70326de4365337e24fde6))
* **audio:** drop unused DSP convenience paths ([8e5fb9c](https://github.com/thedavidweng/openkara/commit/8e5fb9c4d28d5c5b70e2a486c89aef982504cb60))
* **audio:** remove superseded manual preload API ([7c9f0b9](https://github.com/thedavidweng/openkara/commit/7c9f0b9df3c5892fd7c3beba2f12c8a5451f9c3a))
* **audio:** remove unused resolver adapters ([3a07d20](https://github.com/thedavidweng/openkara/commit/3a07d209407f36edf53424f98dec40bc2b5239c0))
* **cache:** simplify library persistence ([b44f2f0](https://github.com/thedavidweng/openkara/commit/b44f2f0791a8596f1a8f1f5b133b2b29a0d4bc1c))
* **catalog:** remove unreachable import and match plumbing ([b99ba3d](https://github.com/thedavidweng/openkara/commit/b99ba3d7751441e81512813a9c8d148fa90f278e))
* **cdg:** simplify seekable renderer pipeline ([cb0454b](https://github.com/thedavidweng/openkara/commit/cb0454b6ca995d70246449102c9ec3343fb664d6))
* **contracts:** add queue, preview, pinning, runtime-delete contracts and auto-wire lyrics/cdg ([b715ae2](https://github.com/thedavidweng/openkara/commit/b715ae2ad77ec8a9058a6a89f52f545f956ef3fc))
* **desktop:** own event wiring and flatten workspace ([c3403f5](https://github.com/thedavidweng/openkara/commit/c3403f5b7b4bdfe4339bebfbf8eca8a165ce9136))
* **i18n:** add stem/instrumental menu keys and drop fallback helper ([cd6c782](https://github.com/thedavidweng/openkara/commit/cd6c7824498a69f9654b3d7803c4f2ce8a8d736c))
* **library:** consolidate import and metadata helpers ([ff9849a](https://github.com/thedavidweng/openkara/commit/ff9849afc9c92e53ba4e39fc5bd349e112426c17))
* **library:** publish mutations per library ([01b6668](https://github.com/thedavidweng/openkara/commit/01b6668d79d3addab5b7fd29342369ce9aa30e70))
* **model:** drop Tauri IPC DTO mirrors ([07bee43](https://github.com/thedavidweng/openkara/commit/07bee432a5c48f5ce4cd3fbc9e4e4fc9f332f6bf))
* **remote:** consolidate OAuth provider flow ([8cf281a](https://github.com/thedavidweng/openkara/commit/8cf281a450fca2ef8bc5648ab16e354749306a06))
* **remote:** consolidate provider and registration plumbing ([edf2f3b](https://github.com/thedavidweng/openkara/commit/edf2f3b59bad69ac8b68d5635404e85e0131598f))
* **remote:** drop RemoveRemoteLibrary superseded by DeleteLibrary ([08e2d08](https://github.com/thedavidweng/openkara/commit/08e2d0881a4c5b104528ef32edb1f1a1cff9a485))
* **remote:** remove obsolete object deletion and cache repair ([8741b11](https://github.com/thedavidweng/openkara/commit/8741b111bd375f0eabef7cd5d04e651084e512b6))
* **remote:** replace control-plane state machine with SQLite ATTACH merge and LRU cache ([3357183](https://github.com/thedavidweng/openkara/commit/33571834f024e5a2e91f86a05706783390c00c3a))
* **remote:** replace sync engine with published snapshots ([6a536fe](https://github.com/thedavidweng/openkara/commit/6a536fe10d01a831d4f417ee6e440ca0d077c2a3))
* **remote:** streamline media range cache ([b9456dc](https://github.com/thedavidweng/openkara/commit/b9456dc46503d101e235c3cb278fadaa3081500e))
* replace legacy Tauri/React stack with Go/MyGo application ([afc0e49](https://github.com/thedavidweng/openkara/commit/afc0e49e7884b10b00ea4b479fd4c2cff2450015))
* **separator:** drop multi-slot runtime state and libvorbisenc FFI (-1,573 LOC) ([d5fb787](https://github.com/thedavidweng/openkara/commit/d5fb7878d1c18fffa6962633efe77bb241780f6d))
* **separator:** remove dead command surface ([5e4ba9c](https://github.com/thedavidweng/openkara/commit/5e4ba9cba250f54f7093151a6db4fa778fc5ad79))
* **separator:** simplify batch and artifact bootstrap ([201d770](https://github.com/thedavidweng/openkara/commit/201d770d7507a5f95d0372a7f1ae9105be3c738e))
* **services:** drop legacy source migration, pool lyrics HTTP, and slim peripheral services ([e114d8a](https://github.com/thedavidweng/openkara/commit/e114d8a430c09b46f85f3fbf23832d67987c14ca))
* **settings:** redesign settings window and library flows ([fdd4c17](https://github.com/thedavidweng/openkara/commit/fdd4c173f0128d477f3e0d9bf6a7509ca9e722c8))
* share QR bitmap rendering ([013d04d](https://github.com/thedavidweng/openkara/commit/013d04d11a0f63e4cf450f6cc57a37ac04b49471))
* share queue item preparation across entry points ([f2a8c78](https://github.com/thedavidweng/openkara/commit/f2a8c78bbaeea16a9c0c8f19b685e875495625fa))
* **sourcehost:** consolidate protocol runtime helpers ([b331d60](https://github.com/thedavidweng/openkara/commit/b331d60e9569506fd47211719cb7aca1607e6cde))
* **sources,catalog,lyrics:** consolidate modules and prune duplicate helpers (-737 LOC) ([8414f8d](https://github.com/thedavidweng/openkara/commit/8414f8d983d55c99c0cd665b011a002023a9107f))
* **uikit:** use native controls for single-use widgets ([67814b3](https://github.com/thedavidweng/openkara/commit/67814b3a61c76e626cb5d75881c6bc8db4730a62))
* **ui:** localize feature dialogs ([8e9d264](https://github.com/thedavidweng/openkara/commit/8e9d26458625d5cea8052e1333ed5cb089351d83))
* **ui:** move uistate to state package as Store ([be3458e](https://github.com/thedavidweng/openkara/commit/be3458e04172d5fb29e7a4585641c1bdc114873f))
* **ui:** remove dead widgets and share playback actions ([c524c4a](https://github.com/thedavidweng/openkara/commit/c524c4ae9959ae18bd2148bb6d2eddd1b62c343d))
* **ui:** replace store service dispatchers with direct service calls ([aacd9d7](https://github.com/thedavidweng/openkara/commit/aacd9d7f4cfdc0747ec1edec50dfad3cf5796a83))
* **ui:** share playback and translation operations ([801dc42](https://github.com/thedavidweng/openkara/commit/801dc42e941b087416e44f68dad0ddbad255015c))
* **ui:** unify declarative uikit primitives and cut UI layers by 3,153 LOC ([34c37c0](https://github.com/thedavidweng/openkara/commit/34c37c0e3959c064be777a5148ff97f56209fc83))
* **video:** reuse the catalog YouTube URL parser ([d7755f6](https://github.com/thedavidweng/openkara/commit/d7755f65dfa746c8a766eec54c6e8b5fddd64d99))
* **windows:** drop unused AirPlay native view override ([84cc29e](https://github.com/thedavidweng/openkara/commit/84cc29e9e4d87b46f3ad41caab51758a10bbcfe3))
* **windows:** rebuild audience, streaming, sign-in, and YouTube surfaces ([39170ce](https://github.com/thedavidweng/openkara/commit/39170ce32f0e39789bc3bfdf8a99ff0e274657ea))
* **windows:** simplify streaming tables and sign-in flow ([bc2c269](https://github.com/thedavidweng/openkara/commit/bc2c269e83670b1fec99833ced02280d50b98c1f))


### Documentation

* **adr:** record the whole-snapshot remote model ([5780a50](https://github.com/thedavidweng/openkara/commit/5780a5060315cd6a70b6753e3b2a82986c206872))
* **lyrics:** drop stale romanization limitation ([69443b0](https://github.com/thedavidweng/openkara/commit/69443b04e21977537dd532707463ec8290d1e9ae))
* record the AirPlay stream design ([c61cc9d](https://github.com/thedavidweng/openkara/commit/c61cc9df7e072fb22b217dde0bed0f9ca9193d7b))

## [0.23.1](https://github.com/thedavidweng/openkara/compare/v0.23.0...v0.23.1) (2026-12-11)


### Bug Fixes

* **ui:** size the switch thumb in pixels so it reaches the end of the track ([#791](https://github.com/thedavidweng/openkara/issues/791)) ([c4a9325](https://github.com/thedavidweng/openkara/commit/c4a9325b9016073e52b1666f7aad4eb3bbf0ad0e))


### Performance

* **separator:** overlap GPU inference with stem composition ([75bdef2](https://github.com/thedavidweng/openkara/commit/75bdef23944e7ff692a4dbe2a2194268f96ea83f))

## [0.23.0](https://github.com/thedavidweng/openkara/compare/v0.22.1...v0.23.0) (2026-12-11)


### Features

* **ui:** return to the lyrics from the now playing area ([4adb05b](https://github.com/thedavidweng/openkara/commit/4adb05be43a03e18de1e988aa344f23b6848a34c))


### Bug Fixes

* **deps:** bump serde_json to 1.0.157 for RUSTSEC-2026-0649/0650 ([#783](https://github.com/thedavidweng/openkara/issues/783)) ([70f950b](https://github.com/thedavidweng/openkara/commit/70f950bfe9505d99f4eff95c1daff519f599d82d))
* **lyrics:** re-place the lines when one changes height ([5b92818](https://github.com/thedavidweng/openkara/commit/5b9281819652799bb8ffcf757f209ed66e62f162))


### Refactoring

* **architecture:** isolate Tauri behind platform adapters ([#778](https://github.com/thedavidweng/openkara/issues/778)) ([50081d6](https://github.com/thedavidweng/openkara/commit/50081d6a7655707ac7f5d4e19662155ebeb210e1))

## [0.22.1](https://github.com/thedavidweng/openkara/compare/v0.22.0...v0.22.1) (2026-12-07)


### Performance

* **import:** parallelize artwork generation, dedupe shared covers, batch DB writes ([#774](https://github.com/thedavidweng/openkara/issues/774)) ([8bafa4a](https://github.com/thedavidweng/openkara/commit/8bafa4a6e0d662b76237b627ca751842e2d34966))
* **separator:** switch spectral STFT/ISTFT to f32 FFT with cached OLA envelope ([#775](https://github.com/thedavidweng/openkara/issues/775)) ([b1ed5ce](https://github.com/thedavidweng/openkara/commit/b1ed5ce915b54ce79e4551e19b7b4d5a695f8487))


### Refactoring

* decompose catalog store into domain slices ([#772](https://github.com/thedavidweng/openkara/issues/772)) ([2f4bec0](https://github.com/thedavidweng/openkara/commit/2f4bec07f42e26482cd7aad2ef086af7fa5c24f8))
* **remote:** deduplicate app-side WebDAV HTTP client onto openkara-remote ([#773](https://github.com/thedavidweng/openkara/issues/773)) ([aac2e7d](https://github.com/thedavidweng/openkara/commit/aac2e7d7210ff32ca53d2baa9faa0c70cd23344d))

## [0.22.0](https://github.com/thedavidweng/openkara/compare/v0.21.1...v0.22.0) (2026-12-05)


### Features

* **sources:** add multitrack Online Preview, pitch/tempo DSP, and duet TTML lyrics ([#765](https://github.com/thedavidweng/openkara/issues/765)) ([e5f3890](https://github.com/thedavidweng/openkara/commit/e5f38907275d3d127c03ae0bea2b9c8df0cbfcba))


### Bug Fixes

* **ci:** isolate Windows PowerShell zip extraction from PS7 module path ([#754](https://github.com/thedavidweng/openkara/issues/754)) ([c6ca170](https://github.com/thedavidweng/openkara/commit/c6ca1704f269d5fde222b71ae236a54e52bee517))
* **deps:** resolve ws advisory GHSA-37g9-w4hg-h9qr ([#766](https://github.com/thedavidweng/openkara/issues/766)) ([12b353f](https://github.com/thedavidweng/openkara/commit/12b353fa575c39e6d5591f6c25729ed05dc9f981))
* **player:** fit key/tempo control in compact playback bar ([#768](https://github.com/thedavidweng/openkara/issues/768)) ([f2e9ba6](https://github.com/thedavidweng/openkara/commit/f2e9ba64bbcfbd9ccd51a9e8be658de47aba0e6d))

## [0.21.1](https://github.com/thedavidweng/OpenKara/compare/v0.21.0...v0.21.1) (2026-11-25)


### Bug Fixes

* **ci:** ignore unpatched dev-only picomatch ReDoS advisory ([2eac599](https://github.com/thedavidweng/OpenKara/commit/2eac5999ad27b67d17f19f39734319839a93a783))
* **ci:** keep Flatpak runtime updates off read-only image layers ([ac841d5](https://github.com/thedavidweng/OpenKara/commit/ac841d5083efa02797880c97beedcbb3e9723e20))
* **ci:** stop the Windows UIA smoke from hanging on Preferences ([1ee3322](https://github.com/thedavidweng/OpenKara/commit/1ee3322377ec54c48e0a5dd4b97642211a5e005f))
* **deps:** bump cookie to 0.18.3 for RUSTSEC-2026-0594 ([#750](https://github.com/thedavidweng/OpenKara/issues/750)) ([3f2a365](https://github.com/thedavidweng/OpenKara/commit/3f2a3655d9fa00b187d2bf12f5b4e2081bbd9601))
* **deps:** bump url to 2.5.9 for RUSTSEC-2026-0592 ([#735](https://github.com/thedavidweng/OpenKara/issues/735)) ([1949d1e](https://github.com/thedavidweng/OpenKara/commit/1949d1e2d054aa6d3ae3be72ee52cb41ac1c088c))
* restore ONNX Runtime downloads and sync Flatpak cargo sources ([#752](https://github.com/thedavidweng/OpenKara/issues/752)) ([c36c8fd](https://github.com/thedavidweng/OpenKara/commit/c36c8fda8833d70a8731daa978c784afcc5918ee))
* **settings:** keep Preferences and source actions from wrapping ([#733](https://github.com/thedavidweng/OpenKara/issues/733)) ([bc6afb4](https://github.com/thedavidweng/OpenKara/commit/bc6afb41f8b76dfdb1fc6b60b7b4ffd4253a1e69))

## [0.21.0](https://github.com/thedavidweng/OpenKara/compare/v0.20.0...v0.21.0) (2026-11-10)


### Features

* **lyrics:** ask a song's Streaming Source for its lyrics ([#715](https://github.com/thedavidweng/OpenKara/issues/715)) ([48caefb](https://github.com/thedavidweng/OpenKara/commit/48caefbeaa09d323ae8df00a498b35ec07b950d7))
* **search:** search the library and every Streaming Source at once ([#694](https://github.com/thedavidweng/OpenKara/issues/694)) ([70759ea](https://github.com/thedavidweng/OpenKara/commit/70759ead8e79e3405a08840cc502d8184bbf163a))
* **sources:** add optional ISRC to streaming tracks (protocol 2.1) ([#695](https://github.com/thedavidweng/OpenKara/issues/695)) ([3eb9a25](https://github.com/thedavidweng/OpenKara/commit/3eb9a25372e3c4c731bb4a20ee206d8dea33808c))
* **sources:** import a playable version from another source after confirmation ([#696](https://github.com/thedavidweng/OpenKara/issues/696)) ([11d94da](https://github.com/thedavidweng/OpenKara/commit/11d94da88fe20a9b50dafa1791f27408fd049416))
* **sources:** include the official Source Registry and auto-update its sources ([#692](https://github.com/thedavidweng/OpenKara/issues/692)) ([f3a62d9](https://github.com/thedavidweng/OpenKara/commit/f3a62d9a8340f4c6b7d7bc6981919949daab138f))
* **sources:** let a web sign-in accept one of several cookie names ([#703](https://github.com/thedavidweng/OpenKara/issues/703)) ([43fe3f1](https://github.com/thedavidweng/OpenKara/commit/43fe3f12d2887b85b4f8e725b7d57ab035b985c6))
* **sources:** match playable versions for a whole streaming playlist ([#697](https://github.com/thedavidweng/OpenKara/issues/697)) ([c5343ea](https://github.com/thedavidweng/OpenKara/commit/c5343ea641816113602b6986f09b1655e78b6556))
* **ui:** adopt shadcn/ui on Base UI for the source screens ([#701](https://github.com/thedavidweng/OpenKara/issues/701)) ([68b5da4](https://github.com/thedavidweng/OpenKara/commit/68b5da4e947d7a6e43aced3dd52ab15440793d6c))
* **website:** load interactive preview on scroll ([#691](https://github.com/thedavidweng/OpenKara/issues/691)) ([3cc416b](https://github.com/thedavidweng/OpenKara/commit/3cc416b690dfea94de9b2e21cd9903f4e6e24e01))


### Bug Fixes

* dispatch checks for new release pull requests ([#686](https://github.com/thedavidweng/OpenKara/issues/686)) ([e734889](https://github.com/thedavidweng/OpenKara/commit/e73488952afc34fdbd8aaf189815936205b36414))
* route CI checks by changed paths ([#678](https://github.com/thedavidweng/OpenKara/issues/678)) ([7bce4d3](https://github.com/thedavidweng/OpenKara/commit/7bce4d3b1c19858e3a2b1af5c01e7e29bd164dab))
* **sidebar:** keep source names and song titles readable beside row status ([#707](https://github.com/thedavidweng/OpenKara/issues/707)) ([1e504dd](https://github.com/thedavidweng/OpenKara/commit/1e504dd077c754f17573a9f81e83ed0e00cceb73))
* **sources:** do not keep a limit stop as a source error ([#706](https://github.com/thedavidweng/OpenKara/issues/706)) ([c2723e9](https://github.com/thedavidweng/OpenKara/commit/c2723e9683b0a657eea7354ac03b6fe9e30624a5))
* **sources:** give imported streaming songs the source's title, artist and cover ([#705](https://github.com/thedavidweng/OpenKara/issues/705)) ([46b34a2](https://github.com/thedavidweng/OpenKara/commit/46b34a227f65d95fd359d8c4d5eec6dbd4768c71))
* **sources:** keep the current package when its replacement fails ([#704](https://github.com/thedavidweng/OpenKara/issues/704)) ([837f44e](https://github.com/thedavidweng/OpenKara/commit/837f44e36e84c419f6bd7e84ffe05fd3cd383599))
* **sources:** rework Streaming Source settings, sign-in and missing-library recovery ([#699](https://github.com/thedavidweng/OpenKara/issues/699)) ([9c8d565](https://github.com/thedavidweng/OpenKara/commit/9c8d5655ff95316a3d1fc5788ce06e271abe1ef2))
* **website:** restore preview start button layout ([#690](https://github.com/thedavidweng/OpenKara/issues/690)) ([e26fc2b](https://github.com/thedavidweng/OpenKara/commit/e26fc2b679cbcf6407f4e3f6ecab8f2734cf1be5))


### Performance

* **sources:** return listings before artwork loads and reuse connections ([#702](https://github.com/thedavidweng/OpenKara/issues/702)) ([39502ae](https://github.com/thedavidweng/OpenKara/commit/39502ae3981cf727f47a786147ab9e8acbb9c8e6))

## [0.20.0](https://github.com/thedavidweng/OpenKara/compare/v0.19.2...v0.20.0) (2026-11-03)


### ⚠ BREAKING CHANGES

* OpenKara requires macOS 14.0 or later.

### Features

* **remote:** land the remaining Remote Repository core and Streaming Sources feature tickets ([#656](https://github.com/thedavidweng/OpenKara/issues/656)) ([6e22afe](https://github.com/thedavidweng/OpenKara/commit/6e22afe881254a7a6e5dcd70916462b80cefd48b))
* validate WebGPU and use official runtimes ([#674](https://github.com/thedavidweng/OpenKara/issues/674)) ([99d7f8a](https://github.com/thedavidweng/OpenKara/commit/99d7f8a3287d377f42814f677741e2851d041d34))


### Bug Fixes

* **ci:** avoid unrelated coverage collectors ([#661](https://github.com/thedavidweng/OpenKara/issues/661)) ([6684368](https://github.com/thedavidweng/OpenKara/commit/668436812a7838e889f47a45490dcef09ebb8a65))
* **ci:** unbreak main and nightly CI pending live registry publication ([#657](https://github.com/thedavidweng/OpenKara/issues/657)) ([255cc46](https://github.com/thedavidweng/OpenKara/commit/255cc46aa56e2b289fa316b6c1e00e02f45797de))
* **ci:** update macOS runners and mirror action input ([#663](https://github.com/thedavidweng/OpenKara/issues/663)) ([a399889](https://github.com/thedavidweng/OpenKara/commit/a399889ebc7cb4570fad93a8b32575b98d2de43d))
* **flatpak:** update GNOME runtime to 51 ([#669](https://github.com/thedavidweng/OpenKara/issues/669)) ([f60bf12](https://github.com/thedavidweng/OpenKara/commit/f60bf128f16437c56f57495ae3b7ed957a8d2afb))
* **flatpak:** use current Cargo config filename ([#668](https://github.com/thedavidweng/OpenKara/issues/668)) ([15ce8c2](https://github.com/thedavidweng/OpenKara/commit/15ce8c2ea4b1fecebcb3d3b0c234324863e69cb0))
* focus interactive preview after activation ([#653](https://github.com/thedavidweng/OpenKara/issues/653)) ([919923b](https://github.com/thedavidweng/OpenKara/commit/919923b6a09af05fc9b90ca67df848e97952f638))
* improve website accessibility and performance ([#650](https://github.com/thedavidweng/OpenKara/issues/650)) ([7c75645](https://github.com/thedavidweng/OpenKara/commit/7c75645fc5c5b0e9eca4f2869dbd94d79a2f4710))
* include stylesheets in unused-file checks ([#666](https://github.com/thedavidweng/OpenKara/issues/666)) ([58bbcd7](https://github.com/thedavidweng/OpenKara/commit/58bbcd77d5e400b5b3ab36f9e33a38b0fa1b966c))
* **remote:** harden publication rebase ([#658](https://github.com/thedavidweng/OpenKara/issues/658)) ([7935120](https://github.com/thedavidweng/OpenKara/commit/79351200899ea0b5ac4aea86502af59ba413292d))
* remove CoreML and repair runtime progress ([933eecd](https://github.com/thedavidweng/OpenKara/commit/933eecd6a463457396cd946f26a9ac22b8bc4f5b))
* remove CoreML execution provider ([23a23f8](https://github.com/thedavidweng/OpenKara/commit/23a23f87f22723975cdbfcb6ab2401a79e997062))
* **windows:** embed manifest without linker conflicts ([#665](https://github.com/thedavidweng/OpenKara/issues/665)) ([1d4dfd9](https://github.com/thedavidweng/OpenKara/commit/1d4dfd9c1ec0817acac3b3675254b570469df9c2))


### Performance Improvements

* load interactive preview on demand ([#652](https://github.com/thedavidweng/OpenKara/issues/652)) ([238660d](https://github.com/thedavidweng/OpenKara/commit/238660dbb70f8a883bd0324a62ed39b00c347139))

## [0.19.2](https://github.com/thedavidweng/OpenKara/compare/v0.19.1...v0.19.2) (2026-10-29)


### Bug Fixes

* **bundle:** drop licenseFile so the DMG mounts without a license prompt ([#646](https://github.com/thedavidweng/OpenKara/issues/646)) ([e4d50e2](https://github.com/thedavidweng/OpenKara/commit/e4d50e2f6682954fb8e010ae5ff79a8d18826a56))

## [0.19.1](https://github.com/thedavidweng/OpenKara/compare/v0.19.0...v0.19.1) (2026-10-29)


### Bug Fixes

* **license:** declare AGPL-3.0-only on every product surface ([#643](https://github.com/thedavidweng/OpenKara/issues/643)) ([803f2e0](https://github.com/thedavidweng/OpenKara/commit/803f2e0921cc2fb87bd4c8f87a15ab75188aafe9))

## [0.19.0](https://github.com/thedavidweng/OpenKara/compare/v0.18.2...v0.19.0) (2026-10-29)


### Features

* sandboxed streaming sources, remote repository core, faster build and CI (specs [#589](https://github.com/thedavidweng/OpenKara/issues/589)/[#590](https://github.com/thedavidweng/OpenKara/issues/590)/[#591](https://github.com/thedavidweng/OpenKara/issues/591)) ([#629](https://github.com/thedavidweng/OpenKara/issues/629)) ([59d9d9c](https://github.com/thedavidweng/OpenKara/commit/59d9d9c72e040c4b2bee4e3ed5494b57deb34b96))


### Bug Fixes

* **playback:** keep the lyric clock on the stem sample rate ([#631](https://github.com/thedavidweng/OpenKara/issues/631)) ([f405d0e](https://github.com/thedavidweng/OpenKara/commit/f405d0ef50af275010633f01d58d55d686287c9b))

## [0.18.2](https://github.com/thedavidweng/OpenKara/compare/v0.18.1...v0.18.2) (2026-10-26)


### Bug Fixes

* **source-host:** match pinned runtime entry by path component ([#588](https://github.com/thedavidweng/OpenKara/issues/588)) ([819fae9](https://github.com/thedavidweng/OpenKara/commit/819fae92e794c42438370b6c1757e23e8d05ae0d)), closes [#579](https://github.com/thedavidweng/OpenKara/issues/579)

## [0.18.1](https://github.com/thedavidweng/OpenKara/compare/v0.18.0...v0.18.1) (2026-10-26)


### Bug Fixes

* **ci:** run Docker workflow scanner on full Ubuntu runner ([#585](https://github.com/thedavidweng/OpenKara/issues/585)) ([f3ebef4](https://github.com/thedavidweng/OpenKara/commit/f3ebef45aaecfe6fc3a0366b5bf909e1e5a370d7))
* **security:** move the source runtime and CI to Node 24.22.1 ([#577](https://github.com/thedavidweng/OpenKara/issues/577)) ([#581](https://github.com/thedavidweng/OpenKara/issues/581)) ([28a79c9](https://github.com/thedavidweng/OpenKara/commit/28a79c962a2aac3ef8157f9ba6d63c3d8d7f130e))
* **security:** resolve open code-scanning alerts ([#582](https://github.com/thedavidweng/OpenKara/issues/582)) ([dc82bae](https://github.com/thedavidweng/OpenKara/commit/dc82bae110bb440516b8bef9fceb6bf192cb67f3))

## [0.18.0](https://github.com/thedavidweng/OpenKara/compare/v0.17.3...v0.18.0) (2026-10-23)


### Features

* **streaming:** install online sources as signed Streaming Source packages ([#558](https://github.com/thedavidweng/OpenKara/issues/558)) ([3fffabe](https://github.com/thedavidweng/OpenKara/commit/3fffabe45baa59bd0bfccedb4e08d7ab45afa6ea))


### Bug Fixes

* **packaging:** add AppImageUpdate metadata and delta publication ([#531](https://github.com/thedavidweng/OpenKara/issues/531)) ([d30f93a](https://github.com/thedavidweng/OpenKara/commit/d30f93ad15fd84c79b688a29354ad6d902394b6b))

## [0.17.3](https://github.com/thedavidweng/OpenKara/compare/v0.17.2...v0.17.3) (2026-10-22)


### Bug Fixes

* **ci:** keep the copyable CLA sign phrase in every bot comment ([#565](https://github.com/thedavidweng/OpenKara/issues/565)) ([0dd2059](https://github.com/thedavidweng/OpenKara/commit/0dd2059ed1ce14b0dfcd8912d8c544b5b2b094ef))
* **separator:** add opt-in DirectML graph fusion disable ([#475](https://github.com/thedavidweng/OpenKara/issues/475)) ([b01c58f](https://github.com/thedavidweng/OpenKara/commit/b01c58f110823757961461c7e927fe7d5a447a10))

## [0.17.2](https://github.com/thedavidweng/OpenKara/compare/v0.17.1...v0.17.2) (2026-10-22)


### Bug Fixes

* **deps:** clear RUSTSEC-2026-0382 and -0383 in the Tauri lockfile ([#560](https://github.com/thedavidweng/OpenKara/issues/560)) ([c171cca](https://github.com/thedavidweng/OpenKara/commit/c171cca2a0ffc328adb46c81b820373c72af02ab))

## [0.17.1](https://github.com/thedavidweng/OpenKara/compare/v0.17.0...v0.17.1) (2026-10-19)


### Bug Fixes

* **deps:** align notification npm and Rust versions ([#541](https://github.com/thedavidweng/OpenKara/issues/541)) ([5790271](https://github.com/thedavidweng/OpenKara/commit/5790271d80f0d8bf0f50b76de989ce549fb8dbca))

## [0.17.0](https://github.com/thedavidweng/OpenKara/compare/v0.16.2...v0.17.0) (2026-10-19)


### Features

* **ci:** publish non-blocking bundle size evidence ([#543](https://github.com/thedavidweng/OpenKara/issues/543)) ([a0c7d43](https://github.com/thedavidweng/OpenKara/commit/a0c7d430dbb3fc8910a0dfa53822c2fe6eeae595))


### Bug Fixes

* **ci:** require workflow lint and classify Flatpak node sources ([#532](https://github.com/thedavidweng/OpenKara/issues/532)) ([7a1f88d](https://github.com/thedavidweng/OpenKara/commit/7a1f88df5a7c432e9fe0ecbbe5c143b190e52f5a))
* update aws-lc build dependencies ([#534](https://github.com/thedavidweng/OpenKara/issues/534)) ([cd6ce7d](https://github.com/thedavidweng/OpenKara/commit/cd6ce7da40b5ba0089a5039217375dfdb667f16e))
* update updater and zip dependencies ([#533](https://github.com/thedavidweng/OpenKara/issues/533)) ([fbac684](https://github.com/thedavidweng/OpenKara/commit/fbac6840438e7f03bee3c2bb0cee392b2fb08af9))

## [0.16.2](https://github.com/thedavidweng/OpenKara/compare/v0.16.1...v0.16.2) (2026-10-17)


### Bug Fixes

* **ci:** sign macOS releases on Apple Silicon runners ([#528](https://github.com/thedavidweng/OpenKara/issues/528)) ([4b0933a](https://github.com/thedavidweng/OpenKara/commit/4b0933a4c1b8f7b3f3b7391c3a4bdf349d522c52))

## [0.16.1](https://github.com/thedavidweng/OpenKara/compare/v0.16.0...v0.16.1) (2026-10-17)


### Bug Fixes

* **release:** require Developer ID signing and notarization on macOS ([#525](https://github.com/thedavidweng/OpenKara/issues/525)) ([69987a8](https://github.com/thedavidweng/OpenKara/commit/69987a8e26c410d28c5b4710a9288d29efe0916e))

## [0.16.0](https://github.com/thedavidweng/OpenKara/compare/v0.15.0...v0.16.0) (2026-10-10)


### Features

* **website:** serve the site at openkara.blahaj.uk ([20d2ae0](https://github.com/thedavidweng/OpenKara/commit/20d2ae02bb69425b7183e6462f3c04b2a9f80791))


### Bug Fixes

* **ci:** add always-reporting Packaging Gate and pin cc &lt; 1.6.0 for aws-lc-sys ([#500](https://github.com/thedavidweng/OpenKara/issues/500)) ([505e50c](https://github.com/thedavidweng/OpenKara/commit/505e50c887348e9472be5282bdae5ed8cef759a7))
* **deps:** bump transitive source-map-js past GHSA-68fv-2mgg-jv7q ([d46be9a](https://github.com/thedavidweng/OpenKara/commit/d46be9a4da5f484d37033dd52ef65821e66d884d))
* **deps:** bump transitive source-map-js past GHSA-68fv-2mgg-jv7q ([7edbfa8](https://github.com/thedavidweng/OpenKara/commit/7edbfa834bd8b7980edafe89fac2db1a981699c9))
* **lyrics:** keep brackets inside LRC metadata tag values ([#466](https://github.com/thedavidweng/OpenKara/issues/466)) ([388252b](https://github.com/thedavidweng/OpenKara/commit/388252b105cba7b8e45a6ff758c2b375cbc59e6c))
* **packaging:** regenerate flatpak node sources for the source-map-js bump ([8380a04](https://github.com/thedavidweng/OpenKara/commit/8380a0470eab5810aec5ad20a5587f4e5c29c7c1))
* **packaging:** regenerate flatpak node sources for the source-map-js bump ([a963713](https://github.com/thedavidweng/OpenKara/commit/a963713ceba017f7938e5c5263d7108f5a6c11e0))
* **rust:** migrate DownloadSemaphore off deprecated fetch_update ([1a9634d](https://github.com/thedavidweng/OpenKara/commit/1a9634de4d53fc03c96ec8537cfe8ba157f470c9))

## [0.15.0](https://github.com/thedavidweng/OpenKara/compare/v0.14.0...v0.15.0) (2026-09-21)


### Features

* **lyrics:** acquire word-timed AMLL lyrics and show supplied romanization ([c3a5383](https://github.com/thedavidweng/OpenKara/commit/c3a53830dda4c3880f8bae5658a7da2695b55f4a))
* **lyrics:** acquire word-timed AMLL lyrics and show supplied romanization ([0eba178](https://github.com/thedavidweng/OpenKara/commit/0eba178113d039e6d0738ab9b524fec3b21f7738))
* **lyrics:** in-house AMLL-like focus stage and One Last Kiss demo ([af24351](https://github.com/thedavidweng/OpenKara/commit/af243518bfff1ed6c5f10e950cc615322e7a910b))
* **lyrics:** ship an in-house AMLL-like focus stage and One Last Kiss demo ([2309483](https://github.com/thedavidweng/OpenKara/commit/230948347b41cf5c69dd95ac11b6754cdcab1185))
* **preview:** slim the landing mock and keep playback interactive ([2223a8e](https://github.com/thedavidweng/OpenKara/commit/2223a8e6453fddb0c7c7f5acfc994e35c27a5e2a))
* snap lyric browse and slim the landing preview ([4aa2910](https://github.com/thedavidweng/OpenKara/commit/4aa291071ff05acb642a9b7db79758f1b33c7c5d))


### Bug Fixes

* **ci:** unblock rust gates for toolchain and advisory drift ([ce549bc](https://github.com/thedavidweng/OpenKara/commit/ce549bcd25eeea2684a2fab2499d55414359605f))
* **ci:** update the nightly release in place instead of recreating it ([e095d68](https://github.com/thedavidweng/OpenKara/commit/e095d680a6324bf93ca4add61e0c76e91e9c82a3))
* **hooks:** run knip on commit and drop the duplicate preview export ([8c9591c](https://github.com/thedavidweng/OpenKara/commit/8c9591c24f79e95ed70190be7ccc86fedeb70555))
* **lyrics:** address CodeRabbit review on the focus stage ([48f0668](https://github.com/thedavidweng/OpenKara/commit/48f0668002f00e9db9ee1eafa43d5117536fd338))
* **lyrics:** close review gaps in karaoke, blur, and preview ([5e9f099](https://github.com/thedavidweng/OpenKara/commit/5e9f099718de71428429199ff0a3648a763c3b6d))
* **lyrics:** drop stale romanization after an AMLL upgrade ([6129a7f](https://github.com/thedavidweng/OpenKara/commit/6129a7f27f841be931ee59f024d7b6b6f81e2e42))
* **lyrics:** drop stale snap velocity and close review gaps ([ae99fa1](https://github.com/thedavidweng/OpenKara/commit/ae99fa1bb5f3d9f4bafa90eb95a2fcc9132947ad))
* **lyrics:** restore free browse and polish karaoke romanization ([89b37b0](https://github.com/thedavidweng/OpenKara/commit/89b37b045548ba99cc925c4c9e88133f03c7dd52))
* **lyrics:** restore free scroll and polish karaoke display ([d0f502b](https://github.com/thedavidweng/OpenKara/commit/d0f502bb11ee481699e239ac42f688d4aad18544))
* **lyrics:** snap browse scroll onto a line and tighten the focus stage ([ab07ee8](https://github.com/thedavidweng/OpenKara/commit/ab07ee8e8ed53c7a3dce747184a9523e45006f32))
* **lyrics:** type the preview catalog and simplify TTML roman fallback ([da36ef9](https://github.com/thedavidweng/OpenKara/commit/da36ef94cd8d859eeca4b1b013993476782b9a3a))
* **lyrics:** wait for karaoke wipe before visual assertions ([bfad50c](https://github.com/thedavidweng/OpenKara/commit/bfad50cd1ae939054359d61f6751e5826ed39482))
* **lyrics:** wipe romanization in sync and lead with One Last Kiss ([0d15f83](https://github.com/thedavidweng/OpenKara/commit/0d15f83acd047072454126489895c158dc178436))
* **packaging:** pin lyric-romanizer 0.3.1 so Flatpak sources match the lockfile ([0f0ef13](https://github.com/thedavidweng/OpenKara/commit/0f0ef133f80d3923eeb49fbc38be6461d7f1e566))
* **preview:** escape unused-module alias paths for CodeQL ([784f745](https://github.com/thedavidweng/OpenKara/commit/784f7458172e1bdc9cd2de91847b366e61ce8d57))
* **preview:** ignore preview double-clicks and honor loop start ([95937d2](https://github.com/thedavidweng/OpenKara/commit/95937d291edbc21563c5ba2302abca8f2f3ffca4))
* **preview:** let landing demo song rows receive clicks ([699377f](https://github.com/thedavidweng/OpenKara/commit/699377f0d0ffef84d27c49352264ada97c2a445a))
* **preview:** let landing demo song rows receive clicks ([1730c9d](https://github.com/thedavidweng/OpenKara/commit/1730c9dfe902f50e7c745c6705b0910c4a5f6ffb))
* **preview:** let test lyric overrides win over catalog lyrics ([5a35f3a](https://github.com/thedavidweng/OpenKara/commit/5a35f3a74dc453f0e77cd2a5a5d4e5b1f8521661))
* **preview:** start Earfquake at 00:23 and switch demo songs ([1083dfe](https://github.com/thedavidweng/OpenKara/commit/1083dfe9b1976c2078c28e3af52ce3de428029d6))
* **preview:** start Earfquake at 00:23 and switch demo songs ([5c8e193](https://github.com/thedavidweng/OpenKara/commit/5c8e1932da0cb95f2811216cdd81cb52c7b728b3))
* **settings:** serialize optimistic preference writes ([b153b65](https://github.com/thedavidweng/OpenKara/commit/b153b6549341d5ae88ca2de2eaa5da0b06aa6a6b))
* **settings:** serialize optimistic preference writes ([4a4b0ec](https://github.com/thedavidweng/OpenKara/commit/4a4b0eca288087d9f2d2547e57cd4fbb111e081f))
* **test:** stabilize WebKit alphabet Home/End and keep karaoke masks ([8c11582](https://github.com/thedavidweng/OpenKara/commit/8c1158284a8c26a6682afe50795b6b201b34228a))
* **tests:** use as_chunks in phase7 spectral npy parsing ([dc43de4](https://github.com/thedavidweng/OpenKara/commit/dc43de44525da666635c761b7d79969196fc2240))


### Performance Improvements

* **lyrics:** load romanizer engines on demand ([588e386](https://github.com/thedavidweng/OpenKara/commit/588e38671fb370df1a6f25f0eb1e5130917b0637))
* **lyrics:** load romanizer engines on demand ([af1c78d](https://github.com/thedavidweng/OpenKara/commit/af1c78dba04bd0f84c401a394f8fd8e9d2d93a61))

## [0.14.0](https://github.com/thedavidweng/OpenKara/compare/v0.13.2...v0.14.0) (2026-08-13)


### Features

* **catalog:** advance embedded snapshot to generation 13 (static-CRT Windows runtimes) ([d6b9505](https://github.com/thedavidweng/OpenKara/commit/d6b9505bfe98268a91115148ed8dfb3aac7d39c6))
* **catalog:** advance embedded snapshot to generation 13 (static-CRT Windows runtimes) ([e33703d](https://github.com/thedavidweng/OpenKara/commit/e33703d520b584f9f7c8141b642f43e7bda2c40c)), closes [#363](https://github.com/thedavidweng/OpenKara/issues/363)


### Bug Fixes

* **audio:** advance crossfade overlap cursors by produced frames ([7c450f1](https://github.com/thedavidweng/OpenKara/commit/7c450f1d0a52b0ecbd505aab5ca0d9bdd2bb9ddd)), closes [#376](https://github.com/thedavidweng/OpenKara/issues/376)
* **audio:** keep fade gain on post-swap samples in crossfade branch ([9e0491b](https://github.com/thedavidweng/OpenKara/commit/9e0491bc66d03303f5543cb00ec587cb3d052748)), closes [#375](https://github.com/thedavidweng/OpenKara/issues/375)
* **audio:** keep transport clock advancing at exactly zero volume ([b756c8a](https://github.com/thedavidweng/OpenKara/commit/b756c8a92be0a7c498a6956b2967a62588c2b09b)), closes [#379](https://github.com/thedavidweng/OpenKara/issues/379)
* **audio:** stop resampler cache panicking on the realtime callback ([9ea613e](https://github.com/thedavidweng/OpenKara/commit/9ea613e24fc66a7dee3d037c54aebf1c11444ed0)), closes [#378](https://github.com/thedavidweng/OpenKara/issues/378)
* **library:** never persist an active_library_id that is not in the registry ([bb05681](https://github.com/thedavidweng/OpenKara/commit/bb0568153de94a24b47a74e58078ad0c69457021)), closes [#381](https://github.com/thedavidweng/OpenKara/issues/381)
* **library:** reset integrity selection and skipped count for reportless cleanups ([a19ce05](https://github.com/thedavidweng/OpenKara/commit/a19ce052457494dafdf169ea2fbe8174793a8ea5)), closes [#389](https://github.com/thedavidweng/OpenKara/issues/389)
* **library:** stop the remote wizard reporting success for a failed activation ([0e18010](https://github.com/thedavidweng/OpenKara/commit/0e180102dc816e0e255320386d8b9ce42de1d749)), closes [#385](https://github.com/thedavidweng/OpenKara/issues/385)
* **library:** validate the delete confirmation name inside the dialog ([f8e49a2](https://github.com/thedavidweng/OpenKara/commit/f8e49a29787210a6910f29bdf5d5ba290ba5a1f8)), closes [#387](https://github.com/thedavidweng/OpenKara/issues/387)
* **lyrics:** rederive the active word from state on line changes ([e5319c8](https://github.com/thedavidweng/OpenKara/commit/e5319c838d173dbcfcbc2ac0ed4af8eea98605fa)), closes [#384](https://github.com/thedavidweng/OpenKara/issues/384)
* **playback:** stop the stale fetch-event listener when its source is replaced ([d1b3ed2](https://github.com/thedavidweng/OpenKara/commit/d1b3ed2b4d4180a01e51a8931c028d4e425eeb99)), closes [#382](https://github.com/thedavidweng/OpenKara/issues/382)
* **progress:** hide an interrupted model download-complete flash ([d2bddf5](https://github.com/thedavidweng/OpenKara/commit/d2bddf5422b93ee41ec6c5107bacbd8692b72227)), closes [#386](https://github.com/thedavidweng/OpenKara/issues/386)
* **remote:** give the durable operation executor a shutdown signal ([a3606d8](https://github.com/thedavidweng/OpenKara/commit/a3606d8d13c807012c7df895a4546264b16398cd)), closes [#383](https://github.com/thedavidweng/OpenKara/issues/383)
* resolve 15 open bugs across audio, runtime threads, library registry, and frontend UI ([4c66fab](https://github.com/thedavidweng/OpenKara/commit/4c66fab28ccdea3428d57d12f39519c7c8285f85))
* **runtime:** surface bootstrap failure phase instead of blaming the network ([#365](https://github.com/thedavidweng/OpenKara/issues/365)) ([d169dca](https://github.com/thedavidweng/OpenKara/commit/d169dcae63e9e673cf76a12e58f5130a41dfab44)), closes [#362](https://github.com/thedavidweng/OpenKara/issues/362)
* **separator:** drop the app-local VC++ CRT deployment superseded by static-CRT runtimes ([992e7d1](https://github.com/thedavidweng/OpenKara/commit/992e7d1d40337938e21b8abf2c058a71ee23fab4))
* **separator:** drop the app-local VC++ CRT deployment superseded by static-CRT runtimes ([a21b7ff](https://github.com/thedavidweng/OpenKara/commit/a21b7ff86aeea3d9b33d672c2ff79f2a81023ba6)), closes [#363](https://github.com/thedavidweng/OpenKara/issues/363)
* **separator:** install same-id runtime updates whose archive digest changed ([e76e790](https://github.com/thedavidweng/OpenKara/commit/e76e790e09f138d24decb2f4eef84007db6e9d30)), closes [#394](https://github.com/thedavidweng/OpenKara/issues/394)
* **separator:** install the refreshed catalog runtime on separation-triggered bootstrap ([6897238](https://github.com/thedavidweng/OpenKara/commit/6897238de34d41ed9d239507a551e8bef88d9d5e)), closes [#393](https://github.com/thedavidweng/OpenKara/issues/393)
* **separator:** make the runtime install/update path digest-aware and probe-gated ([c2d95e9](https://github.com/thedavidweng/OpenKara/commit/c2d95e913f82ff674a8a1ea45c51bc40de0d1f79))
* **separator:** name DirectML.dll in the missing-dependency hint and tighten ADR 0025 ([cc56559](https://github.com/thedavidweng/OpenKara/commit/cc5655997f46b1dd8ffccb8a94e1789538739fc6))
* **separator:** never stage or replace the install the active slot names ([db91b26](https://github.com/thedavidweng/OpenKara/commit/db91b261b912aa81f376b35c856b90a9739c30d8))
* **separator:** release the runtime load latch when the loader panics ([ad37649](https://github.com/thedavidweng/OpenKara/commit/ad376490abe812818c5780b00848ef3d36d271fa)), closes [#377](https://github.com/thedavidweng/OpenKara/issues/377)
* **separator:** stage the runtime candidate only after its probe succeeds ([3333086](https://github.com/thedavidweng/OpenKara/commit/33330865305c8317dae66beea8ade6382adc0304)), closes [#395](https://github.com/thedavidweng/OpenKara/issues/395)
* **separator:** surface Windows load error and bundle VC++ runtime DLLs ([#284](https://github.com/thedavidweng/OpenKara/issues/284)) ([#361](https://github.com/thedavidweng/OpenKara/issues/361)) ([d32f73d](https://github.com/thedavidweng/OpenKara/commit/d32f73d518d61af848ef96ae4bd47aeca3ddc272))
* **settings:** keep library create and open non-rejecting ([fdb26d6](https://github.com/thedavidweng/OpenKara/commit/fdb26d632a1a55b22189cb84dc6e770183b412a2))
* **settings:** surface model and runtime status read failures ([c86d5b0](https://github.com/thedavidweng/OpenKara/commit/c86d5b0480843f738b7de56cd040b376b1f2aa29)), closes [#388](https://github.com/thedavidweng/OpenKara/issues/388)
* **settings:** treat a failed runtime status read as unavailable ([b20533e](https://github.com/thedavidweng/OpenKara/commit/b20533eb107675a5f92d1841ab28e5d1efbef3b7))

## [0.13.2](https://github.com/thedavidweng/OpenKara/compare/v0.13.1...v0.13.2) (2026-08-10)


### Bug Fixes

* **runtime:** harden ORT DLL load on slow/AV-heavy Windows VMs ([#284](https://github.com/thedavidweng/OpenKara/issues/284)) ([#350](https://github.com/thedavidweng/OpenKara/issues/350)) ([b29ff3f](https://github.com/thedavidweng/OpenKara/commit/b29ff3fede506c68f21ed74480a07742db974b7c))

## [0.13.1](https://github.com/thedavidweng/OpenKara/compare/v0.13.0...v0.13.1) (2026-08-08)


### Features

* **catalog:** advance embedded snapshot to generation 12 ([#347](https://github.com/thedavidweng/OpenKara/issues/347)) ([f5add55](https://github.com/thedavidweng/OpenKara/commit/f5add5568bcc4adc54784b5154c324c97989b569))


### Bug Fixes

* **ci:** self-sufficient release nightly-evidence gate + stabilize Home/End e2e ([#342](https://github.com/thedavidweng/OpenKara/issues/342)) ([8b190f3](https://github.com/thedavidweng/OpenKara/commit/8b190f3e8768ef7092a0a7fce0528ffa782b420e))
* **deps:** override vulnerable transitive nanoid and postcss ([#346](https://github.com/thedavidweng/OpenKara/issues/346)) ([a967fec](https://github.com/thedavidweng/OpenKara/commit/a967fecd3a0d6835d0d0e02eceaa60fc77e9d044))
* **runtime:** fall back to CPU Windows runtime on DirectML load timeout ([#343](https://github.com/thedavidweng/OpenKara/issues/343)) ([df1b6ab](https://github.com/thedavidweng/OpenKara/commit/df1b6abe53d1a8ce732e6619e0b1bdde14b8bb4d))

## [0.13.0](https://github.com/thedavidweng/OpenKara/compare/v0.12.1...v0.13.0) (2026-08-07)


### Features

* **ui:** add copy debug info action on error toasts ([55bf6f3](https://github.com/thedavidweng/OpenKara/commit/55bf6f308e52c5d5e5528cdd5dd98efe70e2a25c))


### Bug Fixes

* address PR review findings still valid in tree ([7c57231](https://github.com/thedavidweng/OpenKara/commit/7c57231603a5ad7d90c8c066b40c1c00582d1809))
* apply CodeRabbit auto-fixes ([030a2fd](https://github.com/thedavidweng/OpenKara/commit/030a2fdb1f95f1bfa5c2f13d9168b2489a976a2d))
* apply CodeRabbit auto-fixes ([862fc10](https://github.com/thedavidweng/OpenKara/commit/862fc10aca9f71ae4632facee5cc53569c30675f))
* **ci:** align pnpm action version with packageManager 11.20.0 ([f6d3037](https://github.com/thedavidweng/OpenKara/commit/f6d303751fbbf81daee8571a1f8a4edad96f542f))
* **ci:** align pnpm pins with packageManager 11.20.0 ([64046b4](https://github.com/thedavidweng/OpenKara/commit/64046b402acaf4e4bb0d4790f747fb69e2c266d4))
* **ci:** re-create draft releases bound to the real tag ([d915a74](https://github.com/thedavidweng/OpenKara/commit/d915a74905867823c43ab986d281b580191284cd))
* pass initial value to useRef in ToastContainer ([e28b450](https://github.com/thedavidweng/OpenKara/commit/e28b4508fb082fc3d7492e42cfdca27cd9be2ca6))
* **runtime:** harden Windows ORT load and sticky app language ([a34b961](https://github.com/thedavidweng/OpenKara/commit/a34b961d9b039a57a937ef1300f18f96ca664d84))
* **runtime:** Windows ORT load, sticky language, agent docs index ([30c4c76](https://github.com/thedavidweng/OpenKara/commit/30c4c76f555c29baae4e3527095b393e91479e88))

## [0.12.1](https://github.com/thedavidweng/OpenKara/compare/v0.12.0...v0.12.1) (2026-08-04)


### Bug Fixes

* address release review findings ([f49323c](https://github.com/thedavidweng/OpenKara/commit/f49323cd3699f1f51cb1218fb0da96e086c3e44e))
* **ci:** resolve nightly-hardening.yml Windows and installed-app failures ([ee00b0e](https://github.com/thedavidweng/OpenKara/commit/ee00b0e7ef5203ac5005941c8c93116cecafc33a))
* **ci:** scope release workflow permissions ([6a7017d](https://github.com/thedavidweng/OpenKara/commit/6a7017d51500ba445f0614852827814f9859787b))
* **ci:** scope release workflow permissions ([624d0ba](https://github.com/thedavidweng/OpenKara/commit/624d0ba34c81d03e5d568e7f546095bfa451c34d))
* close issue 303 release gates and prune remote playback ([96dcd20](https://github.com/thedavidweng/OpenKara/commit/96dcd20e5bb148cb35bbd4eb5a3f0f8e097ed951))
* close release hardening gaps ([4e6f878](https://github.com/thedavidweng/OpenKara/commit/4e6f8786b646527e9ebf44b32b5a5e7209bfc0ee))
* guard stem attachment against stale requests ([f802618](https://github.com/thedavidweng/OpenKara/commit/f802618ef3639326aba86663b32525317ea8b142))
* include e2e dependencies in knip ([de31a6b](https://github.com/thedavidweng/OpenKara/commit/de31a6bd2c61af2ca4dd5bb1fe01b168c9e559c3))
* preserve stale playback cancellation ([cd1d65b](https://github.com/thedavidweng/OpenKara/commit/cd1d65bac9f4b5e500fc63fe3e5b4eeaaa5af8cf))
* **runtime:** terminate bootstrap after completed download ([316f1a6](https://github.com/thedavidweng/OpenKara/commit/316f1a62156511d492674755fe31aa077521f2c3)), closes [#284](https://github.com/thedavidweng/OpenKara/issues/284)
* synchronize playback request invalidation ([652a4ae](https://github.com/thedavidweng/OpenKara/commit/652a4ae0b36d0b0d907a4ee348d55b1b9edd4cb4))
* tighten desktop and stem loading checks ([e404e97](https://github.com/thedavidweng/OpenKara/commit/e404e97ebf57f7da32a5c812d48db1a56bd8e907))

## [0.12.0](https://github.com/thedavidweng/OpenKara/compare/v0.11.0...v0.12.0) (2026-08-02)


### Features

* **release:** auto-publish after assets, then submit distribution PRs ([#309](https://github.com/thedavidweng/OpenKara/issues/309)) ([83a9481](https://github.com/thedavidweng/OpenKara/commit/83a9481f5955250962c8df7c23f9b7a222449519))


### Bug Fixes

* **ci:** stop silent release-please tag failures after merge ([#308](https://github.com/thedavidweng/OpenKara/issues/308)) ([72b0fc8](https://github.com/thedavidweng/OpenKara/commit/72b0fc807d1d82d158293c51f855b05630d22c77))
* **i18n:** route user-facing copy through translations ([#312](https://github.com/thedavidweng/OpenKara/issues/312)) ([c0894d7](https://github.com/thedavidweng/OpenKara/commit/c0894d73c71570cc39d22e5ff2753ef9830b1bfd))
* **release:** apply installation template to draft releases ([#313](https://github.com/thedavidweng/OpenKara/issues/313)) ([ee00738](https://github.com/thedavidweng/OpenKara/commit/ee00738b1af2c7aa0e43c9cdccb02106c57d453b))

## [0.11.0](https://github.com/thedavidweng/OpenKara/compare/v0.10.0...v0.11.0) (2026-08-01)

### Features

- **automation:** add canonical report schema and contract test for release gate ([6f12a2e](https://github.com/thedavidweng/OpenKara/commit/6f12a2e60b80522faffa48afd0256f3d48b2f15a))
- **automation:** add openkara_automation_driver and canonical report builder ([8156c88](https://github.com/thedavidweng/OpenKara/commit/8156c885940160d3bd7420ea328539e8be759252))
- **automation:** validate audio outputs, runtime/model digests, and [#284](https://github.com/thedavidweng/OpenKara/issues/284) assertions ([3b52513](https://github.com/thedavidweng/OpenKara/commit/3b525131d714c347c0ad7cf2b05e677ad1b4b09d))

### Bug Fixes

- **automation:** 1.0 desktop and accessibility release gate ([#305](https://github.com/thedavidweng/OpenKara/issues/305)) ([a072087](https://github.com/thedavidweng/OpenKara/commit/a0720879f2777a245f2341fa0435acf595e2d23c))

## [0.10.0](https://github.com/thedavidweng/OpenKara/compare/v0.9.1...v0.10.0) (2026-07-29)

### Features

- **audio:** make the equalizer readable with named bands, a dB scale, and presets ([#237](https://github.com/thedavidweng/OpenKara/issues/237)) ([#243](https://github.com/thedavidweng/OpenKara/issues/243)) ([46da356](https://github.com/thedavidweng/OpenKara/commit/46da35617369341670ba6efaec5321afb10b9b2d))
- **catalog:** advance the embedded snapshot to generation 9 (reduced runtimes) ([#224](https://github.com/thedavidweng/OpenKara/issues/224)) ([86218ae](https://github.com/thedavidweng/OpenKara/commit/86218aeef14bdbd5f7d33c267f03554ac7f9e418))
- **diagnostics:** show where the model file belongs ([#282](https://github.com/thedavidweng/OpenKara/issues/282)) ([62ace29](https://github.com/thedavidweng/OpenKara/commit/62ace297b63f3f043db79bf181375b1ba54c7e17))
- **i18n:** expand UI language coverage to 17 languages ([#227](https://github.com/thedavidweng/OpenKara/issues/227)) ([#253](https://github.com/thedavidweng/OpenKara/issues/253)) ([02c067a](https://github.com/thedavidweng/OpenKara/commit/02c067a066b2323ff52f7fb653de5b9da0d2a509))
- **lyrics:** add fullscreen lyric alignment toggle and fix audience truncation ([dd06e48](https://github.com/thedavidweng/OpenKara/commit/dd06e48f15710101a634869b95c3e7698bb19dda))
- **lyrics:** fullscreen alignment toggle and audience truncation fixes ([b869144](https://github.com/thedavidweng/OpenKara/commit/b86914415b277cdc4a18f494f0aefb228f245271))
- **model:** consume the openkara-models stable catalog with installed identity ([#179](https://github.com/thedavidweng/OpenKara/issues/179)) ([037a6e6](https://github.com/thedavidweng/OpenKara/commit/037a6e663807a4ab16ab662942c52a37785653d1))
- **observability:** file logging, cross-platform About, and useful debug export ([#231](https://github.com/thedavidweng/OpenKara/issues/231)) ([687da3a](https://github.com/thedavidweng/OpenKara/commit/687da3afef4bf6a79b64031c824b0a03f0b07429))
- **remote:** give a Pre-Publish Conflict a way out, and clear the dead code behind it ([#283](https://github.com/thedavidweng/OpenKara/issues/283)) ([15ef164](https://github.com/thedavidweng/OpenKara/commit/15ef164c37c40145b035fc7a79979f699f221049))
- **runtime:** catalog-driven ONNX Runtime lifecycle with staged activation ([#184](https://github.com/thedavidweng/OpenKara/issues/184)) ([7e36fec](https://github.com/thedavidweng/OpenKara/commit/7e36fec04b87491f5ff3952fa8a68236bc865469))
- **separation:** cancel single-song runs and surface cache hits ([#180](https://github.com/thedavidweng/OpenKara/issues/180), [#181](https://github.com/thedavidweng/OpenKara/issues/181)) ([#183](https://github.com/thedavidweng/OpenKara/issues/183)) ([f6b4e73](https://github.com/thedavidweng/OpenKara/commit/f6b4e73be579a411fc68e6f78d571c2ac2c88da5))
- **separation:** default new separations to four stems ([#185](https://github.com/thedavidweng/OpenKara/issues/185)) ([bd90d76](https://github.com/thedavidweng/OpenKara/commit/bd90d76c79218424c217038e870d397e0cec90a6))
- **separation:** notify natively when a separation finishes unfocused ([#268](https://github.com/thedavidweng/OpenKara/issues/268)) ([1672daf](https://github.com/thedavidweng/OpenKara/commit/1672daff2b09c2a6cab798675b83d5fe29393841))
- **separator:** native STFT/ISTFT for the spectral contract v1 ([#172](https://github.com/thedavidweng/OpenKara/issues/172)) ([#186](https://github.com/thedavidweng/OpenKara/issues/186)) ([ec4f86f](https://github.com/thedavidweng/OpenKara/commit/ec4f86fc32bb150895d4ddf99024d3ffe7a09f2b))
- **separator:** spectral-core stable switch — generation 8 + waveform path deletion ([#172](https://github.com/thedavidweng/OpenKara/issues/172) PR 5) ([#197](https://github.com/thedavidweng/OpenKara/issues/197)) ([b416cdf](https://github.com/thedavidweng/OpenKara/commit/b416cdf7917dc708bf933e095c8706c5025219cb))
- **separator:** typed spectral-core session path ([#172](https://github.com/thedavidweng/OpenKara/issues/172) PR 2) ([#192](https://github.com/thedavidweng/OpenKara/issues/192)) ([0a785a5](https://github.com/thedavidweng/OpenKara/commit/0a785a5ce2da42ecaad1ffd562789ade99067994))
- **settings:** add hide-upgrade-all option and show song count in global progress ([1d02592](https://github.com/thedavidweng/OpenKara/commit/1d02592a3f753c20d6d65becd8bb52597a8278df))
- **shell:** adopt the official updater plugin for in-app updates ([#255](https://github.com/thedavidweng/OpenKara/issues/255)) ([#259](https://github.com/thedavidweng/OpenKara/issues/259)) ([3a60fde](https://github.com/thedavidweng/OpenKara/commit/3a60fde8ca107d2838939fcc5a94f60171c4ae0d))
- **shell:** enforce a single app instance and open URLs through the opener plugin ([#258](https://github.com/thedavidweng/OpenKara/issues/258)) ([18ea7ac](https://github.com/thedavidweng/OpenKara/commit/18ea7acc3396bcf30dfce005a81dd9d935906c04))
- **shell:** persist main window geometry across launches ([#267](https://github.com/thedavidweng/OpenKara/issues/267)) ([b31f375](https://github.com/thedavidweng/OpenKara/commit/b31f375b860c3ab81a449884175c4b258da43a92)), closes [#263](https://github.com/thedavidweng/OpenKara/issues/263)
- **standards:** adopt product quality baselines ([#295](https://github.com/thedavidweng/OpenKara/issues/295)) ([25ffb95](https://github.com/thedavidweng/OpenKara/commit/25ffb9502c345532fb53f0a2578a8425ea718a87))
- **test:** automate release acceptance gates ([#294](https://github.com/thedavidweng/OpenKara/issues/294)) ([87c23a8](https://github.com/thedavidweng/OpenKara/commit/87c23a80503dd9c14e8c4186436e0d237d6cfca2))

### Bug Fixes

- **audience:** let fullscreen lyrics own the whole monitor and hide controls on pointer idle ([#234](https://github.com/thedavidweng/OpenKara/issues/234)) ([#241](https://github.com/thedavidweng/OpenKara/issues/241)) ([7a1d9df](https://github.com/thedavidweng/OpenKara/commit/7a1d9df4082055fe7142d0d12a3d9c06e94594b4))
- **audio:** keep the accompaniment master and its sub-stems in lockstep ([#235](https://github.com/thedavidweng/OpenKara/issues/235)) ([#240](https://github.com/thedavidweng/OpenKara/issues/240)) ([e75a5e9](https://github.com/thedavidweng/OpenKara/commit/e75a5e9564ee666ddb1ecca0f0b684be20612ad1))
- **audio:** recover playback when the output device disconnects ([#273](https://github.com/thedavidweng/OpenKara/issues/273)) ([7a9d0a5](https://github.com/thedavidweng/OpenKara/commit/7a9d0a594994b614d3cee930a25d5075a0a99214)), closes [#250](https://github.com/thedavidweng/OpenKara/issues/250)
- **bootstrap:** make the model-download failed banner recoverable ([#217](https://github.com/thedavidweng/OpenKara/issues/217)) ([#220](https://github.com/thedavidweng/OpenKara/issues/220)) ([f66947d](https://github.com/thedavidweng/OpenKara/commit/f66947daafcbb8a4f60b557452632723879d011a))
- **bootstrap:** resume artifact downloads instead of restarting them ([#281](https://github.com/thedavidweng/OpenKara/issues/281)) ([dc83f4f](https://github.com/thedavidweng/OpenKara/commit/dc83f4f563ae823cc6123414d9d551a10a9cc50f))
- **cache:** preserve songs.language through the legacy schema rebuild ([#221](https://github.com/thedavidweng/OpenKara/issues/221)) ([c9f4e0a](https://github.com/thedavidweng/OpenKara/commit/c9f4e0af17a96eacfcc3fe2fd4f839fbe11cc84d)), closes [#219](https://github.com/thedavidweng/OpenKara/issues/219)
- **ci:** portable model digest verification in spectral-candidate ([#196](https://github.com/thedavidweng/OpenKara/issues/196)) ([f7afd8a](https://github.com/thedavidweng/OpenKara/commit/f7afd8ae71f13a26e54b8494491110866329a791))
- **ci:** set GH_REPO in generate-checksums job ([2a08ba7](https://github.com/thedavidweng/OpenKara/commit/2a08ba7e5bd866fbee535105bc18df389032cce5))
- **ci:** stabilize runtime and lyrics validation ([#293](https://github.com/thedavidweng/OpenKara/issues/293)) ([b8ff5e2](https://github.com/thedavidweng/OpenKara/commit/b8ff5e248e11b91dd7e93357ef1240adc34cf884))
- **clippy:** resolve lint errors and workflow shellcheck warnings ([8cd4239](https://github.com/thedavidweng/OpenKara/commit/8cd42390daf28f87d69f3d7b875b5d1d210022e9))
- **config:** atomic write + corruption recovery to end the boot brick ([#208](https://github.com/thedavidweng/OpenKara/issues/208)) ([#211](https://github.com/thedavidweng/OpenKara/issues/211)) ([cd520d8](https://github.com/thedavidweng/OpenKara/commit/cd520d8d79b9c8fdaba3cb1a5d7c3ac4940d1182))
- **e2e:** deflake webkit lyrics-follow and muted-stem tests, surface flaky counts in CI ([#218](https://github.com/thedavidweng/OpenKara/issues/218)) ([#222](https://github.com/thedavidweng/OpenKara/issues/222)) ([102df50](https://github.com/thedavidweng/OpenKara/commit/102df502c41bc3685c4c8381a068044888d8f385))
- **eq:** remove auto-preamp cancellation so band gains act as absolute boosts ([a90aa20](https://github.com/thedavidweng/OpenKara/commit/a90aa20190999bf724f8beb0ede807b21371ac31))
- **hooks:** skip the pre-push gates when a push only deletes remote refs ([#257](https://github.com/thedavidweng/OpenKara/issues/257)) ([fa5cadc](https://github.com/thedavidweng/OpenKara/commit/fa5cadc525b0a153cf45680b816efe2c718a0a82))
- **hooks:** stop passing oxfmt-ignored src-tauri files to the pre-commit hook ([#193](https://github.com/thedavidweng/OpenKara/issues/193)) ([b2ec4f3](https://github.com/thedavidweng/OpenKara/commit/b2ec4f3d20635800d22a8afe7c47bac72739c8d3))
- **i18n:** translate remote-library flow strings for zh-CN ([#209](https://github.com/thedavidweng/OpenKara/issues/209)) ([#212](https://github.com/thedavidweng/OpenKara/issues/212)) ([1881b6c](https://github.com/thedavidweng/OpenKara/commit/1881b6c05a975909f8670e31b4bf21a33d404fe6))
- **library:** atomic media import and net downgrade savings ([#206](https://github.com/thedavidweng/OpenKara/issues/206), [#207](https://github.com/thedavidweng/OpenKara/issues/207)) ([#213](https://github.com/thedavidweng/OpenKara/issues/213)) ([a09a3f0](https://github.com/thedavidweng/OpenKara/commit/a09a3f04b0563c9803b2777264007429a1ebc65e))
- **library:** name the destination on the remote-repository connect button ([#238](https://github.com/thedavidweng/OpenKara/issues/238)) ([#244](https://github.com/thedavidweng/OpenKara/issues/244)) ([c8d36ba](https://github.com/thedavidweng/OpenKara/commit/c8d36ba04a256c4bc3f24303742fb43b5a7ca39d))
- **library:** record the two-stem downgrade before deleting what it replaces ([#274](https://github.com/thedavidweng/OpenKara/issues/274)) ([ab0f004](https://github.com/thedavidweng/OpenKara/commit/ab0f00452273043c2c76c2cf4b02faa861f1fe30)), closes [#251](https://github.com/thedavidweng/OpenKara/issues/251)
- **lyrics:** add a Reset button to the lyrics offset control ([#233](https://github.com/thedavidweng/OpenKara/issues/233)) ([#247](https://github.com/thedavidweng/OpenKara/issues/247)) ([772489d](https://github.com/thedavidweng/OpenKara/commit/772489d764b0810836fb84660e2d05d45270f8c4))
- **lyrics:** eliminate alignment-toggle flash by stabilizing LyricLine children ([6771557](https://github.com/thedavidweng/OpenKara/commit/6771557450eb1fc544cb2b3ec31b2d5c5586aff8))
- **lyrics:** keep interleaved romaji out of the lyric list ([#232](https://github.com/thedavidweng/OpenKara/issues/232)) ([#246](https://github.com/thedavidweng/OpenKara/issues/246)) ([8bdb68b](https://github.com/thedavidweng/OpenKara/commit/8bdb68b162675f46f02efb20ea5cf2ac4aed118a))
- **lyrics:** make seekable lyric button fill width to restore centered text ([a96c343](https://github.com/thedavidweng/OpenKara/commit/a96c3436f7b38fa0e9617443063912abe051d37e))
- **lyrics:** pin the romanization script from SongLanguage and bump lyric-romanizer to 0.3.0 ([#248](https://github.com/thedavidweng/OpenKara/issues/248)) ([#252](https://github.com/thedavidweng/OpenKara/issues/252)) ([d659b88](https://github.com/thedavidweng/OpenKara/commit/d659b8818a084f2d7251a6d9a833f21bec2ce41a))
- **lyrics:** stabilize scroll follow across ambience, layout, and resize ([#214](https://github.com/thedavidweng/OpenKara/issues/214)) ([6dbefb1](https://github.com/thedavidweng/OpenKara/commit/6dbefb1550b015db6baba04f878bb8f865b723a9))
- **lyrics:** stop auto-upgrade from overwriting user-authored lyrics ([#203](https://github.com/thedavidweng/OpenKara/issues/203)) ([#215](https://github.com/thedavidweng/OpenKara/issues/215)) ([525a2c7](https://github.com/thedavidweng/OpenKara/commit/525a2c78ff44e9bfe36926f400f50ce1b345e54a))
- **release:** gate tag/version consistency and refresh install docs for 1.0 ([#229](https://github.com/thedavidweng/OpenKara/issues/229)) ([0ad817c](https://github.com/thedavidweng/OpenKara/commit/0ad817ce96cb0ed947f0c203f3dcfbd75cb22dec))
- **remote:** bound streaming range fetches and stream downloads to disk ([#204](https://github.com/thedavidweng/OpenKara/issues/204), [#205](https://github.com/thedavidweng/OpenKara/issues/205)) ([#216](https://github.com/thedavidweng/OpenKara/issues/216)) ([f1afa6e](https://github.com/thedavidweng/OpenKara/commit/f1afa6edd2cc7f0d59a96e9f20911d5a1191c59b))
- restore playback clock and unify managed runtime ([#178](https://github.com/thedavidweng/OpenKara/issues/178)) ([030053c](https://github.com/thedavidweng/OpenKara/commit/030053cba7d2f1bc6c6b62cad3f5c8718a871668))
- **runtime:** make the ONNX Runtime install succeed and report one truth ([#236](https://github.com/thedavidweng/OpenKara/issues/236)) ([#245](https://github.com/thedavidweng/OpenKara/issues/245)) ([8ec7cd5](https://github.com/thedavidweng/OpenKara/commit/8ec7cd5bf6d2e357c720dd1ad83ea39bfdfc837a))
- **runtime:** surface the first-install ONNX Runtime download as a named task ([#226](https://github.com/thedavidweng/OpenKara/issues/226)) ([#230](https://github.com/thedavidweng/OpenKara/issues/230)) ([40f2d5b](https://github.com/thedavidweng/OpenKara/commit/40f2d5b6301cf3681577c58e348b4f738013432a))
- **setup:** make the first-run flow honest about what it is asking ([#272](https://github.com/thedavidweng/OpenKara/issues/272)) ([a5bda41](https://github.com/thedavidweng/OpenKara/commit/a5bda412090c0336ee65e3d5ece8f297a8262377))
- **shell:** isolate ObjC exceptions in the macOS window shell bridge ([#265](https://github.com/thedavidweng/OpenKara/issues/265)) ([3b2b4b0](https://github.com/thedavidweng/OpenKara/commit/3b2b4b0df84379fe87586e1cb92b8e338a409add)), closes [#261](https://github.com/thedavidweng/OpenKara/issues/261)
- **shell:** reveal the main window when the frontend handshake never arrives ([#266](https://github.com/thedavidweng/OpenKara/issues/266)) ([dffb487](https://github.com/thedavidweng/OpenKara/commit/dffb487334481d1ee115da5078163a5eb694c33a)), closes [#260](https://github.com/thedavidweng/OpenKara/issues/260)
- **shell:** stop the launch flash and reveal the window only once it can paint ([#239](https://github.com/thedavidweng/OpenKara/issues/239)) ([#242](https://github.com/thedavidweng/OpenKara/issues/242)) ([fc280cd](https://github.com/thedavidweng/OpenKara/commit/fc280cd04d89c4a38c60da5bf607195e16352531))
- **standards:** apply product quality baselines across the codebase ([#296](https://github.com/thedavidweng/OpenKara/issues/296)) ([1977cc6](https://github.com/thedavidweng/OpenKara/commit/1977cc61e2f94748c2e4327f4322c80bf6f94fd2))
- **ui:** stop painting the same separation progress twice ([#285](https://github.com/thedavidweng/OpenKara/issues/285)) ([11f95d4](https://github.com/thedavidweng/OpenKara/commit/11f95d4902931edd1b1ddeacd540d6e948c0b1af))

### Performance Improvements

- **config:** measured per-target execution-provider defaults ([#170](https://github.com/thedavidweng/OpenKara/issues/170)) ([#199](https://github.com/thedavidweng/OpenKara/issues/199)) ([6ecbdfa](https://github.com/thedavidweng/OpenKara/commit/6ecbdfae54fa8d789e6bbdd1ac51cef3034f0465))
- **library:** serve cover-art thumbnails through the asset protocol ([#271](https://github.com/thedavidweng/OpenKara/issues/271)) ([7cd7c73](https://github.com/thedavidweng/OpenKara/commit/7cd7c73c2bda580c90b6c00dffe591d5b6a7244e))
- **runtime:** size intra-op threads to performance cores on Apple Silicon ([#170](https://github.com/thedavidweng/OpenKara/issues/170)) ([#256](https://github.com/thedavidweng/OpenKara/issues/256)) ([316ef50](https://github.com/thedavidweng/OpenKara/commit/316ef50ae0bd0143a1456f140b10118076fa3efc))
- **separator:** bounded-memory streaming separation with OLA ring buffers ([#176](https://github.com/thedavidweng/OpenKara/issues/176)) ([c3eebe1](https://github.com/thedavidweng/OpenKara/commit/c3eebe1338e3ac859d7737d07b7abc916266b9ad))
- **separator:** fixed per-chunk working memory for the spectral session ([#172](https://github.com/thedavidweng/OpenKara/issues/172) PR 3) ([#194](https://github.com/thedavidweng/OpenKara/issues/194)) ([9f742cc](https://github.com/thedavidweng/OpenKara/commit/9f742cc4c9439e42496b0e9b5f6700e14550fce0))

## [0.9.1] - 2026-07-22

### 🐛 Bug Fixes

- **scripts**: Copy .nupkg to .zip stub for Expand-Archive on Windows
