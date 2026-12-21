(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);
  const els = {
    language: $("language"), banner: $("banner"), toast: $("toast"),
    emptyNow: $("empty-now"), nowPlaying: $("now-playing"), nowArt: $("now-art"), nowTitle: $("now-title"), nowArtist: $("now-artist"),
    seek: $("seek"), position: $("position"), duration: $("duration"), playPause: $("play-pause"), playIcon: $("play-icon"), next: $("next"),
    lyricsList: $("lyrics-list"), lyricsOffset: $("lyrics-offset"), offsetValue: $("offset-value"),
    volume: $("volume"), volumeValue: $("volume-value"), stemControls: $("stem-controls"), vocals: $("vocals"), vocalsValue: $("vocals-value"),
    accompaniment: $("accompaniment"), accompanimentValue: $("accompaniment-value"), pitchValue: $("pitch-value"), tempoValue: $("tempo-value"),
    search: $("search"), singerRow: $("singer-row"), singer: $("singer"), searchStatus: $("search-status"), results: $("results"),
    queueList: $("queue-list"), queueBadge: $("queue-badge"), micToggle: $("mic-toggle"), micIcon: $("mic-icon"), micMeter: $("mic-meter"),
    micTitle: $("mic-title"), micStatus: $("mic-status"), micKeepOpen: $("mic-keep-open"), micGain: $("mic-gain"), micGainValue: $("mic-gain-value"),
    micReverb: $("mic-reverb"), micReverbValue: $("mic-reverb-value"), popFilter: $("pop-filter"),
    miniPlayer: $("mini-player"), miniOpen: $("mini-open"), miniTitle: $("mini-title"), miniPlay: $("mini-play"), miniNext: $("mini-next"),
  };

  const icons = {
    play: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5v14l11-7z"/></svg>',
    pause: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 5h4v14H6zm8 0h4v14h-4z"/></svg>',
    mic: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 15a4 4 0 0 0 4-4V6a4 4 0 1 0-8 0v5a4 4 0 0 0 4 4zm7-4a7 7 0 0 1-14 0H3a9 9 0 0 0 8 8.94V23h2v-3.06A9 9 0 0 0 21 11h-2z"/></svg>',
  };

  const pairingToken = decodeURIComponent(location.hash.slice(1) || "");
  let strings = {};
  let languages = [];
  let snapshot = null;
  let receivedAt = 0;
  let eventSource = null;
  let activeTab = "now";
  let searchTimer = 0;
  let searchLoaded = false;
  let queueSignature = "";
  let lyricsSignature = "";
  let activeLyric = -2;
  let bannerTimer = 0;
  let toastTimer = 0;

  let micSession = null;
  let micPhase = "idle";
  let micMessage = null;
  let micFailed = false;
  let localPeak = 0;
  let loadedLanguage = "";
  let searchSequence = 0;

  function t(key, vars = {}) {
    let value = strings[key] || key.split(".").pop() || key;
    for (const [name, replacement] of Object.entries(vars)) {
      value = value.replaceAll(`{{${name}}}`, String(replacement));
    }
    return value;
  }

  function fmtTime(ms) {
    if (!Number.isFinite(ms) || ms < 0) ms = 0;
    const total = Math.floor(ms / 1000);
    const minutes = Math.floor(total / 60);
    return `${minutes}:${String(total % 60).padStart(2, "0")}`;
  }

  function currentPosition() {
    const now = snapshot?.now;
    if (!now) return 0;
    const elapsed = now.playing ? (performance.now() - receivedAt) * (now.tempo || 1) : 0;
    return Math.min(now.positionMs + elapsed, now.durationMs || Infinity);
  }

  function showBanner(message, transient = false) {
    clearTimeout(bannerTimer);
    if (!message) {
      els.banner.hidden = true;
      return;
    }
    els.banner.textContent = message;
    els.banner.hidden = false;
    if (transient) bannerTimer = setTimeout(() => { els.banner.hidden = true; }, 5000);
  }

  function showToast(message) {
    clearTimeout(toastTimer);
    els.toast.textContent = message;
    els.toast.hidden = false;
    toastTimer = setTimeout(() => { els.toast.hidden = true; }, 2200);
  }

  // Player states a host reaches in normal use read as plain sentences.
  const errorMessages = { queueEmpty: "phone.lastSong", noTrack: "phone.nothingPlaying" };

  async function parseError(response) {
    try {
      const data = await response.json();
      if (errorMessages[data.error]) {
        const error = new Error(t(errorMessages[data.error]));
        error.localized = true;
        return error;
      }
      return new Error(data.message || data.error || response.statusText);
    } catch {
      return new Error(response.statusText || `HTTP ${response.status}`);
    }
  }

  async function post(path, payload, pairedOnly = true) {
    const response = await fetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-OpenKara-Phone": "1" },
      body: JSON.stringify(payload || {}),
    });
    if (!response.ok) {
      if (response.status === 401 && pairedOnly) showBanner(t("phone.noToken"));
      throw await parseError(response);
    }
    return response.json().catch(() => ({}));
  }

  function action(promise) {
    promise.catch((error) => showBanner(error.localized ? error.message : t("phone.failed", { message: error.message }), true));
  }

  function preferredLanguage() {
    const saved = localStorage.getItem("openkara.phone.lang") || "follow";
    if (saved !== "follow") return saved;
    return snapshot?.language || "";
  }

  async function loadI18n() {
    const wanted = preferredLanguage();
    const query = wanted ? `?lang=${encodeURIComponent(wanted)}` : "";
    const response = await fetch(`api/i18n${query}`);
    if (!response.ok) return;
    const data = await response.json();
    strings = data.strings || {};
    languages = data.languages || [];
    loadedLanguage = data.language || wanted || "en";
    document.documentElement.lang = loadedLanguage;
    renderLanguageSelect();
    applyStaticI18n();
  }

  function renderLanguageSelect() {
    const saved = localStorage.getItem("openkara.phone.lang") || "follow";
    els.language.textContent = "";
    const follow = document.createElement("option");
    follow.value = "follow";
    follow.textContent = t("phone.followComputer");
    els.language.append(follow);
    for (const language of languages) {
      const option = document.createElement("option");
      option.value = language.code;
      option.textContent = language.native_name || language.code;
      els.language.append(option);
    }
    els.language.value = saved;
  }

  function applyStaticI18n() {
    document.querySelectorAll("[data-i18n]").forEach((node) => { node.textContent = t(node.dataset.i18n); });
    document.querySelectorAll("[data-i18n-placeholder]").forEach((node) => { node.placeholder = t(node.dataset.i18nPlaceholder); });
    document.querySelectorAll("[data-i18n-aria-label]").forEach((node) => { node.setAttribute("aria-label", t(node.dataset.i18nAriaLabel)); });
    els.seek.setAttribute("aria-label", t("player.seek"));
    els.next.setAttribute("aria-label", t("player.next"));
    els.miniNext.setAttribute("aria-label", t("player.next"));
    els.micIcon.innerHTML = icons.mic;
    render();
  }

  async function pairIfNeeded() {
    if (pairingToken) {
      await post("api/pair", { token: pairingToken }, false);
      history.replaceState(null, "", location.pathname);
      return true;
    }
    const response = await fetch("api/state");
    return response.ok;
  }

  function applyTick(tick) {
    receivedAt = performance.now();
    showBanner(null);
    if (!snapshot) return;
    if (typeof tick.micActive === "boolean") {
      snapshot.micActive = tick.micActive;
    }
    if (snapshot.microphone && typeof tick.micLevel === "number") {
      snapshot.microphone.level = tick.micLevel;
    }
    if (snapshot.now && tick.hasNow) {
      const playingChanged = snapshot.now.playing !== tick.playing;
      const tempoChanged = snapshot.now.tempo !== tick.tempo;
      snapshot.now.positionMs = tick.positionMs;
      snapshot.now.playing = tick.playing;
      snapshot.now.tempo = tick.tempo;
      if (playingChanged) {
        els.playIcon.innerHTML = snapshot.now.playing ? icons.pause : icons.play;
        els.playPause.setAttribute("aria-label", snapshot.now.playing ? t("player.pause") : t("player.play"));
        renderMini();
      }
      if (tempoChanged) {
        els.tempoValue.textContent = `${(snapshot.now.tempo || 1).toFixed(2)}×`;
      }
      renderClock();
    }
  }

  function connectEvents() {
    if (eventSource) eventSource.close();
    eventSource = new EventSource("api/events");
    eventSource.onmessage = (event) => {
      const first = !snapshot;
      const previousLanguage = snapshot?.language;
      snapshot = JSON.parse(event.data);
      document.body.classList.toggle("trusted", snapshot.guest === false);
      document.body.classList.toggle("guest-control", snapshot.guest && snapshot.guestFullControl);
      if (first && snapshot.guest) setTab("browse");
      receivedAt = performance.now();
      showBanner(null);
      const saved = localStorage.getItem("openkara.phone.lang") || "follow";
      if (saved === "follow" && snapshot.language && snapshot.language !== loadedLanguage && snapshot.language !== previousLanguage) {
        void loadI18n();
      }
      render();
    };
    eventSource.addEventListener("tick", (event) => {
      applyTick(JSON.parse(event.data));
    });
    eventSource.onerror = connectionLost;
  }

  function connectionLost() {
    // Wait for a fresh server snapshot before restoring guest controls.
    document.body.classList.remove("guest-control");
    showBanner(t("phone.lost"));
  }

  // An idle EventSource can stay open while a phone goes offline. Discard
  // it so a buffered event cannot reinstate the old permission on return.
  window.addEventListener("offline", () => {
    if (!snapshot?.guest) return;
    eventSource?.close();
    eventSource = null;
    connectionLost();
  });
  window.addEventListener("online", () => {
    if (snapshot?.guest && !eventSource) connectEvents();
  });

  function setTab(tab) {
    activeTab = tab;
    document.querySelectorAll(".tabs button").forEach((button) => {
      if (button.dataset.tab === tab) button.setAttribute("aria-current", "page");
      else button.removeAttribute("aria-current");
    });
    for (const name of ["now", "browse", "queue", "mic"]) {
      $(`panel-${name}`).hidden = name !== tab;
    }
    if (tab === "browse" && !searchLoaded) searchLibrary();
    renderMini();
  }

  function setRangeFill(input) {
    const min = Number(input.min || 0);
    const max = Number(input.max || 1);
    const value = Number(input.value || 0);
    const percent = max > min ? ((value - min) / (max - min)) * 100 : 0;
    input.style.setProperty("--fill", `${Math.max(0, Math.min(100, percent))}%`);
  }

  function setRange(input, value, text) {
    if (document.activeElement !== input) {
      input.value = String(value);
      setRangeFill(input);
    }
    const label = $(`${input.id}-value`);
    if (label) label.textContent = text;
  }

  function percent(value) { return `${Math.round((value || 0) * 100)}%`; }

  function renderNow() {
    const now = snapshot?.now || null;
    els.emptyNow.hidden = !!now;
    els.nowPlaying.hidden = !now;
    if (!now) return;
    els.nowTitle.textContent = now.title || "";
    els.nowArtist.textContent = now.artist || t("common.unknownArtist");
    const cover = `api/art/${encodeURIComponent(now.songId)}`;
    els.nowArt.onerror = () => els.nowArt.removeAttribute("src");
    if (els.nowArt.dataset.song !== now.songId) {
      els.nowArt.dataset.song = now.songId;
      els.nowArt.src = cover;
    }
    const duration = Math.max(now.durationMs || 0, 1);
    els.seek.max = String(duration);
    if (document.activeElement !== els.seek) {
      els.seek.value = String(Math.min(currentPosition(), duration));
      setRangeFill(els.seek);
    }
    els.duration.textContent = fmtTime(now.durationMs || 0);
    els.playIcon.innerHTML = now.playing ? icons.pause : icons.play;
    els.playPause.setAttribute("aria-label", now.playing ? t("player.pause") : t("player.play"));
    setRange(els.volume, now.volume, percent(now.volume));
    els.stemControls.hidden = !now.stems;
    setRange(els.vocals, now.vocals, percent(now.vocals));
    setRange(els.accompaniment, now.accompaniment, percent(now.accompaniment));
    els.pitchValue.textContent = now.pitch > 0 ? `+${now.pitch}` : String(now.pitch);
    els.tempoValue.textContent = `${(now.tempo || 1).toFixed(2)}×`;
  }

  function renderClock() {
    const now = snapshot?.now;
    if (!now) return;
    const position = currentPosition();
    els.position.textContent = fmtTime(position);
    if (document.activeElement !== els.seek) {
      els.seek.value = String(Math.min(position, Number(els.seek.max || 1)));
      setRangeFill(els.seek);
    }
    updateLyricActive(position);
  }

  function lyricRows() {
    const lyrics = snapshot?.lyrics;
    if (!lyrics || !lyrics.lines?.length) return [];
    return lyrics.lines;
  }

  function renderLyrics() {
    const lyrics = snapshot?.lyrics;
    const lines = lyricRows();
    const signature = lyrics ? `${lyrics.songID || lyrics.songId}|${lyrics.offsetMs || 0}|${lyrics.lines.map((line) => `${line.timeMs}:${line.text}:${line.roman || ""}`).join("\n")}` : "none";
    if (signature === lyricsSignature) return;
    lyricsSignature = signature;
    activeLyric = -2;
    els.lyricsList.textContent = "";
    if (!lines.length) {
      const empty = document.createElement("p");
      empty.className = "no-lyrics";
      empty.textContent = t("lyrics.noLyrics");
      els.lyricsList.append(empty);
    } else {
      for (const [index, line] of lines.entries()) {
        const row = document.createElement("p");
        row.className = "lyric-line";
        row.dataset.line = String(index);
        row.textContent = line.text || "♪";
        if (line.roman) {
          const roman = document.createElement("span");
          roman.className = "lyric-roman";
          roman.textContent = line.roman;
          row.append(roman);
        }
        els.lyricsList.append(row);
      }
    }
    els.lyricsOffset.hidden = !lyrics;
    els.offsetValue.textContent = lyrics ? `${lyrics.offsetMs >= 0 ? "+" : ""}${(lyrics.offsetMs / 1000).toFixed(1)}s` : "0.0s";
  }

  function updateLyricActive(position) {
    const lyrics = snapshot?.lyrics;
    const lines = lyricRows();
    if (!lyrics || !lines.length) return;
    const adjusted = position - (lyrics.offsetMs || 0);
    let current = -1;
    for (let index = 0; index < lines.length; index += 1) {
      if ((lines[index].timeMs || 0) <= adjusted) current = index;
      else break;
    }
    if (current === activeLyric) return;
    activeLyric = current;
    els.lyricsList.querySelectorAll(".lyric-line").forEach((row) => {
      row.classList.toggle("active", Number(row.dataset.line) === current);
    });
    if (current >= 0) {
      const row = els.lyricsList.querySelector(`[data-line="${current}"]`);
      if (row) {
        const rowBox = row.getBoundingClientRect();
        const listBox = els.lyricsList.getBoundingClientRect();
        els.lyricsList.scrollTo({
          top: els.lyricsList.scrollTop + rowBox.top - listBox.top - listBox.height / 2 + rowBox.height / 2,
          behavior: "smooth",
        });
      }
    }
  }

  function rowArt(cover) {
    const art = document.createElement("span");
    art.className = "song-art";
    if (cover) {
      const image = document.createElement("img");
      image.alt = "";
      image.loading = "lazy";
      image.onerror = () => { image.remove(); art.textContent = "♪"; };
      image.src = cover;
      art.append(image);
    } else {
      art.textContent = "♪";
    }
    return art;
  }

  function rowMeta(title, artist, extra) {
    const meta = document.createElement("span");
    meta.className = "row-meta";
    const titleNode = document.createElement("span");
    titleNode.className = "row-title";
    titleNode.textContent = title || "";
    const sub = document.createElement("span");
    sub.className = "row-sub";
    sub.textContent = [artist || t("common.unknownArtist"), extra].filter(Boolean).join(" · ");
    meta.append(titleNode, sub);
    return meta;
  }

  function actionButton(label, className, onClick, text) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = `icon-action ${className || ""}`;
    button.setAttribute("aria-label", label);
    button.title = label;
    button.textContent = text;
    button.addEventListener("click", onClick);
    return button;
  }

  function renderResults(results) {
    els.results.textContent = "";
    for (const song of results || []) {
      const row = document.createElement("div");
      row.className = "song-row";
      const actions = document.createElement("span");
      actions.className = "row-actions";
      actions.append(
        actionButton(t("library.addToQueue"), "primary", () => requestSong(song, false), "+"),
        actionButton(t("phone.playNext"), "playback-control", () => requestSong(song, true), "↥"),
      );
      row.append(rowArt(song.cover), rowMeta(song.title, song.artist, fmtTime(song.durationMs)), actions);
      els.results.append(row);
    }
  }

  function requestSong(song, playNext) {
    const singer = els.singer.value.trim();
    localStorage.setItem("openkara.phone.singer", els.singer.value);
    action(post("api/request", { songId: song.id, singer, playNext }).then(() => {
      showToast(playNext ? t("phone.playNext") : t("phone.requested", { title: song.title }));
    }));
  }

  async function searchLibrary() {
    const sequence = ++searchSequence;
    const query = els.search.value.trim();
    searchLoaded = true;
    els.searchStatus.textContent = t("common.loading");
    try {
      const response = await fetch(`api/search?q=${encodeURIComponent(query)}`);
      if (!response.ok) throw await parseError(response);
      const data = await response.json();
      if (sequence !== searchSequence) return;
      renderResults(data.results || []);
      els.searchStatus.textContent = (data.results || []).length ? "" : t("phone.libraryEmpty");
    } catch (error) {
      if (sequence === searchSequence) els.searchStatus.textContent = error.message;
    }
  }

  function renderQueue() {
    const queue = snapshot?.queue || [];
    const signature = JSON.stringify(queue);
    els.queueBadge.hidden = queue.length === 0;
    els.queueBadge.textContent = String(queue.length);
    if (signature === queueSignature) return;
    queueSignature = signature;
    els.queueList.textContent = "";
    if (!queue.length) {
      const empty = document.createElement("p");
      empty.className = "empty-state";
      empty.textContent = t("queue.empty");
      els.queueList.append(empty);
      return;
    }
    queue.forEach((item, index) => {
      const row = document.createElement("div");
      row.className = "queue-row";
      const actions = document.createElement("span");
      actions.className = "row-actions playback-control";
      const play = actionButton(t("player.play"), "", () => action(post("api/queue", { action: "play", id: item.id })), "▶");
      const up = actionButton(t("queue.moveUp"), "", () => action(post("api/queue", { action: "move", id: item.id, delta: -1 })), "↑");
      const down = actionButton(t("queue.moveDown"), "", () => action(post("api/queue", { action: "move", id: item.id, delta: 1 })), "↓");
      const remove = actionButton(t("phone.remove"), "danger", () => action(post("api/queue", { action: "remove", id: item.id })), "×");
      up.disabled = index === 0;
      down.disabled = index === queue.length - 1;
      actions.append(play, up, down, remove);
      const meta = rowMeta(item.title, item.artist, item.singer || "");
      row.append(rowArt(item.songId ? `api/art/${encodeURIComponent(item.songId)}` : ""), meta, actions);
      els.queueList.append(row);
    });
  }

  function renderMini() {
    const now = snapshot?.now;
    const show = !!now && activeTab !== "now";
    els.miniPlayer.hidden = !show;
    if (!show) return;
    els.miniPlayer.classList.toggle("playing", !!now.playing);
    els.miniTitle.textContent = `${now.title || ""}${now.artist ? ` — ${now.artist}` : ""}`;
    els.miniPlay.innerHTML = now.playing ? icons.pause : icons.play;
    els.miniPlay.setAttribute("aria-label", now.playing ? t("player.pause") : t("player.play"));
  }

  function renderMic() {
    const mic = snapshot?.microphone;
    const live = micPhase === "live";
    els.micToggle.classList.toggle("live", live);
    els.micToggle.setAttribute("aria-label", live ? t("phone.mic.stop") : t("phone.mic.sing"));
    els.micTitle.textContent = live ? t("phone.mic.singing") : t("phone.mic.start");
    let status = t("phone.mic.ready");
    if (micPhase === "starting") status = t("phone.mic.message.connecting");
    else if (live) status = t("phone.mic.tapStop");
    else if (micMessage) status = t(`phone.mic.message.${micMessage}`);
    els.micStatus.textContent = status;
    els.micStatus.classList.toggle("error", micFailed);
    els.micKeepOpen.hidden = !live;
    if (mic) {
      setRange(els.micGain, mic.gain, `${Math.round((mic.gain || 0) * 100)}%`);
      setRange(els.micReverb, mic.reverb, percent(mic.reverb));
      if (document.activeElement !== els.popFilter) els.popFilter.checked = !!mic.popFilter;
    }
  }

  function render() {
    renderNow();
    renderLyrics();
    renderQueue();
    renderMini();
    renderMic();
    els.singerRow.hidden = !snapshot?.rotation?.active;
    if (!els.singer.value) els.singer.value = localStorage.getItem("openkara.phone.singer") || "";
  }

  function stopSinging(message = "stopped", failed = false, disableMonitor = true) {
    const current = micSession;
    micSession = null;
    localPeak = 0;
    micPhase = "idle";
    micMessage = message;
    micFailed = failed;
    if (current) {
      if (current.socket) {
        current.socket.onclose = null;
        current.socket.close();
      }
      current.stream?.getTracks().forEach((track) => track.stop());
      void current.context?.close();
      void current.wakeLock?.release();
    }
    if (disableMonitor) post("api/mic/control", { enabled: false }).catch(() => undefined);
    renderMic();
  }

  async function keepAwake(current) {
    if (!("wakeLock" in navigator) || document.visibilityState !== "visible") return;
    try { current.wakeLock = await navigator.wakeLock.request("screen"); } catch { current.wakeLock = null; }
  }

  async function openAudio() {
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: { echoCancellation: false, noiseSuppression: false, autoGainControl: false, channelCount: 1 },
    });
    const context = new AudioContext({ latencyHint: "interactive" });
    await context.audioWorklet.addModule("/worklet.js");
    const source = context.createMediaStreamSource(stream);
    const capture = new AudioWorkletNode(context, "pcm-capture");
    const mute = context.createGain();
    mute.gain.value = 0;
    source.connect(capture).connect(mute).connect(context.destination);
    await context.resume();
    return { stream, context, capture };
  }

  function connectMic(current) {
    const socket = new WebSocket(`wss://${location.host}/ws/mic`);
    socket.binaryType = "arraybuffer";
    current.socket = socket;
    socket.onopen = () => socket.send(JSON.stringify({ type: "hello", version: 1, sampleRate: current.context.sampleRate }));
    socket.onmessage = (event) => {
      let message;
      try { message = JSON.parse(String(event.data)); } catch { return; }
      if (message.type === "ready") {
        current.ready = true;
        micPhase = "live";
        micMessage = "live";
        micFailed = false;
        renderMic();
      } else if (message.type === "error") {
        stopSinging(message.reason || "lost", true, false);
      }
    };
    socket.onclose = () => {
      if (micSession === current) stopSinging("lost", true, false);
    };
    current.capture.port.onmessage = (event) => {
      localPeak = Math.max(localPeak, event.data.peak || 0);
      if (current.ready && socket.readyState === WebSocket.OPEN && socket.bufferedAmount < 64 * 1024) {
        socket.send(event.data.pcm);
      }
    };
  }

  async function startSinging() {
    if (!navigator.mediaDevices || !("AudioWorkletNode" in window)) {
      micMessage = "noMic";
      micFailed = true;
      renderMic();
      return;
    }
    micPhase = "starting";
    micMessage = "connecting";
    micFailed = false;
    renderMic();
    let audio;
    try {
      audio = await openAudio();
    } catch (error) {
      micPhase = "idle";
      micMessage = error instanceof DOMException && error.name === "NotAllowedError" ? "denied" : "noMic";
      micFailed = true;
      renderMic();
      return;
    }
    try {
      await post("api/mic/control", { enabled: true });
    } catch (error) {
      audio.stream.getTracks().forEach((track) => track.stop());
      void audio.context.close();
      micPhase = "idle";
      micMessage = "off";
      micFailed = true;
      showBanner(t("phone.failed", { message: error.message }), true);
      renderMic();
      return;
    }
    const current = { ...audio, socket: null, ready: false, wakeLock: null };
    micSession = current;
    connectMic(current);
    void keepAwake(current);
  }

  function bindControls() {
    document.querySelectorAll(".tabs button").forEach((button) => button.addEventListener("click", () => setTab(button.dataset.tab)));
    els.playPause.addEventListener("click", () => action(post("api/player", { action: "toggle" })));
    els.next.addEventListener("click", () => action(post("api/player", { action: "next" })));
    els.miniPlay.addEventListener("click", () => action(post("api/player", { action: "toggle" })));
    els.miniNext.addEventListener("click", () => action(post("api/player", { action: "next" })));
    els.miniOpen.addEventListener("click", () => setTab("now"));

    els.seek.addEventListener("change", () => action(post("api/player", { action: "seek", ms: Math.round(Number(els.seek.value)) })));
    els.volume.addEventListener("change", () => action(post("api/player", { action: "volume", level: Number(els.volume.value) })));
    const sendStems = () => action(post("api/player", { action: "stems", vocals: Number(els.vocals.value), accompaniment: Number(els.accompaniment.value) }));
    els.vocals.addEventListener("change", sendStems);
    els.accompaniment.addEventListener("change", sendStems);
    for (const input of [els.seek, els.volume, els.vocals, els.accompaniment, els.micGain, els.micReverb]) {
      input.addEventListener("input", () => setRangeFill(input));
      setRangeFill(input);
    }

    const pitch = () => snapshot?.now?.pitch || 0;
    $("pitch-down").addEventListener("click", () => action(post("api/player", { action: "pitch", semitones: pitch() - 1 })));
    $("pitch-up").addEventListener("click", () => action(post("api/player", { action: "pitch", semitones: pitch() + 1 })));
    $("pitch-reset").addEventListener("click", () => action(post("api/player", { action: "pitch", semitones: 0 })));
    const tempo = () => snapshot?.now?.tempo || 1;
    const tempoStep = (delta) => Math.round((tempo() + delta) * 100) / 100;
    $("tempo-down").addEventListener("click", () => action(post("api/player", { action: "tempo", rate: tempoStep(-0.05) })));
    $("tempo-up").addEventListener("click", () => action(post("api/player", { action: "tempo", rate: tempoStep(0.05) })));
    $("tempo-reset").addEventListener("click", () => action(post("api/player", { action: "tempo", rate: 1 })));

    $("offset-down").addEventListener("click", () => action(post("api/lyrics/offset", { deltaMs: -500 })));
    $("offset-up").addEventListener("click", () => action(post("api/lyrics/offset", { deltaMs: 500 })));
    $("offset-reset").addEventListener("click", () => action(post("api/lyrics/offset", { reset: true, deltaMs: 0 })));

    els.search.addEventListener("input", () => {
      clearTimeout(searchTimer);
      searchTimer = setTimeout(() => { void searchLibrary(); }, 300);
    });
    els.singer.addEventListener("change", () => localStorage.setItem("openkara.phone.singer", els.singer.value));

    els.micToggle.addEventListener("click", () => {
      if (micPhase === "live" || micPhase === "starting") stopSinging();
      else void startSinging();
    });
    const micLevels = () => action(post("api/mic/control", { gain: Number(els.micGain.value), reverb: Number(els.micReverb.value) }));
    els.micGain.addEventListener("change", micLevels);
    els.micReverb.addEventListener("change", micLevels);
    els.popFilter.addEventListener("change", () => action(post("api/mic/control", { popFilter: els.popFilter.checked })));

    els.language.addEventListener("change", () => {
      localStorage.setItem("openkara.phone.lang", els.language.value);
      void loadI18n();
    });
  }

  document.addEventListener("visibilitychange", () => {
    if (micSession && document.visibilityState === "visible") void keepAwake(micSession);
  });

  setInterval(renderClock, 250);
  setInterval(() => {
    localPeak *= 0.88;
    const serverLevel = snapshot?.microphone?.level || 0;
    const level = Math.max(serverLevel, Math.min(1, localPeak * 1.8));
    els.micMeter.style.setProperty("--level", level.toFixed(2));
  }, 100);

  bindControls();
  setTab("now");
  void (async () => {
    await loadI18n();
    try {
      if (!(await pairIfNeeded())) {
        showBanner(t("phone.noToken"));
        return;
      }
      connectEvents();
    } catch (error) {
      showBanner(t("phone.failed", { message: error.message }));
    }
  })();
})();
