(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);
  const els = {
    shell: $("shell"), banner: $("banner"), toast: $("toast"), liveStatus: $("live-status"), liveAlert: $("live-alert"), scrim: $("scrim"), seg: document.querySelector(".seg"),
    panelNowHeading: $("panel-now-heading"), songRow: $("song-row"), emptyNow: $("empty-now"), nowArt: $("now-art"), nowTitle: $("now-title"), nowArtist: $("now-artist"),
    lyricsList: $("lyrics-list"), dock: $("dock"), bar: $("bar"), barFill: $("bar-fill"), seek: $("seek"),
    dockInfo: $("dock-info"), dockSub: $("dock-sub"), dockNext: $("dock-next"), requestOpen: $("request-open"), playPause: $("play-pause"), next: $("next"),
    romanToggle: $("roman-toggle"), focusEnter: $("focus-enter"), focusExit: $("focus-exit"), focusFill: $("focus-fill"), focusTitle: $("focus-title"), focusRemaining: $("focus-remaining"),
    soundOpen: $("sound-open"), soundSheet: $("sound-sheet"), soundDone: $("sound-done"), soundTitle: $("sound-title"),
    lyricsOffset: $("lyrics-offset"), offsetValue: $("offset-value"), offsetReset: $("offset-reset"), offsetDown: $("offset-down"),
    volume: $("volume"), stemControls: $("stem-controls"), vocals: $("vocals"), accompaniment: $("accompaniment"),
    pitchValue: $("pitch-value"), pitchReset: $("pitch-reset"), pitchDown: $("pitch-down"), tempoValue: $("tempo-value"), tempoReset: $("tempo-reset"), tempoDown: $("tempo-down"),
    search: $("search"), linkHint: $("link-hint"), playlistHead: $("playlist-head"), playlistBack: $("playlist-back"), playlistTitle: $("playlist-title"), searchStatus: $("search-status"), results: $("results"),
    panelQueueHeading: $("panel-queue-heading"), queueNow: $("queue-now"), queueArt: $("queue-art"), queueNowTitle: $("queue-now-title"), queuePlay: $("queue-play"), queueNext: $("queue-next"), queueFill: $("queue-fill"),
    queueList: $("queue-list"), queueBadge: $("queue-badge"),
    chips: $("source-chips"), preparing: $("preparing"), preparingHeading: $("preparing-heading"), preparingList: $("preparing-list"),
    queueSheet: $("queue-sheet"), sheetArt: $("queue-sheet-art"), sheetTitle: $("queue-sheet-title"), sheetMeta: $("queue-sheet-meta"),
    sheetFront: $("queue-sheet-front"), sheetUp: $("queue-sheet-up"), sheetDown: $("queue-sheet-down"), sheetRemove: $("queue-sheet-remove"),
    mini: $("mini"), miniArt: $("mini-art"), miniTitle: $("mini-title"), miniArtist: $("mini-artist"), miniFill: $("mini-fill"),
    miniOpen: $("mini-open"), miniPlay: $("mini-play"), miniNext: $("mini-next"),
    requestSheet: $("request-sheet"), requestArt: $("request-art"), requestTitle: $("request-title"), requestMeta: $("request-meta"), singer: $("singer"),
    requestTurn: $("request-turn"), requestAdd: $("request-add"), requestNext: $("request-next"), requestCancel: $("request-cancel"),
    micToggle: $("mic-toggle"), micStage: document.querySelector(".mic-stage"), micMeter: $("mic-meter"), micTitle: $("mic-title"), micStatus: $("mic-status"), micAlert: $("mic-alert"),
    micGate: $("mic-gate"), micNameField: $("mic-name-field"), micName: $("mic-name"), micGateAction: $("mic-gate-action"),
    micGain: $("mic-gain"), micReverb: $("mic-reverb"), popFilter: $("pop-filter"),
    connect: $("connect"), connectTitle: $("connect-title"), connectBody: $("connect-body"), connectForm: $("connect-form"),
    code: $("code"), codeCells: $("code-cells"), connectError: $("connect-error"), connectStatus: $("connect-status"), connectSubmit: $("connect-submit"),
  };

  const svg = (body, solid) => `<svg viewBox="0 0 24 24" aria-hidden="true"${solid ? ' class="solid"' : ""}>${body}</svg>`;
  const icons = {
    play: svg('<path d="M8 5v14l11-7z"/>', true),
    pause: svg('<rect x="6" y="5" width="4" height="14" rx="1"/><rect x="14" y="5" width="4" height="14" rx="1"/>', true),
    next: svg('<path d="M6 5.5v13l9-6.5z"/><rect x="16.5" y="5" width="2.5" height="14" rx="1"/>', true),
    mic: svg('<rect x="9" y="3" width="6" height="12" rx="3"/><path d="M5 11a7 7 0 0 0 14 0M12 18v3"/>'),
    note: svg('<path d="M9 18V6l10-2v12"/><circle cx="7" cy="18" r="2.5"/><circle cx="17" cy="16" r="2.5"/>'),
    sliders: svg('<path d="M4 7h9M17 7h3M4 17h3M11 17h9"/><circle cx="15" cy="7" r="2"/><circle cx="9" cy="17" r="2"/>'),
    expand: svg('<path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5"/>'),
    collapse: svg('<path d="M9 4v5H4M15 4v5h5M9 20v-5H4M15 20v-5h5"/>'),
    plus: svg('<path d="M12 5v14M5 12h14"/>'),
    minus: svg('<path d="M5 12h14"/>'),
    search: svg('<circle cx="11" cy="11" r="6.5"/><path d="M20 20l-4.2-4.2"/>'),
    back: svg('<path d="M15 5l-7 7 7 7"/>'),
    check: svg('<path d="M5 12.5l4.5 4.5L19 7.5"/>'),
    more: svg('<path d="M12 5.5v.01M12 12v.01M12 18.5v.01"/>'),
    close: svg('<path d="M6 6l12 12M18 6L6 18"/>'),
    reset: svg('<path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/>'),
    languages: svg('<path d="M5 8l6 6M4 14l6-6 2-3M2 5h12M7 2h1M22 22l-5-10-5 10M14 18h6"/>'),
    alert: svg('<circle cx="12" cy="12" r="9"/><path d="M12 7v6M12 16.5v.5"/>'),
    qr: svg('<path d="M4 8V5a1 1 0 0 1 1-1h3M16 4h3a1 1 0 0 1 1 1v3M20 16v3a1 1 0 0 1-1 1h-3M8 20H5a1 1 0 0 1-1-1v-3"/><rect x="8" y="8" width="3" height="3"/><rect x="13" y="8" width="3" height="3"/><rect x="8" y="13" width="3" height="3"/><path d="M13 13h3v3"/>'),
  };

  const singerKey = "openkara.phone.singer";
  const romanKey = "openkara.phone.roman";
  const pairedKey = "openkara.phone.paired";
  const followPauseMS = 4000;
  const holdMS = 300;
  const holdSlop = 8;
  const dragEdge = 56;
  const revertMS = 4000;
  const lostNoticeMS = 2500;
  const staleStreamMS = 3000;
  const pairingToken = decodeURIComponent(location.hash.slice(1) || "");
  const guestPage = location.pathname.startsWith("/guest/");
  const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");
  const sections = ["personal", "charts", "featured", "genres", "other"];
  const tabs = ["now", "browse", "queue", "mic"];
  const durations = new Map();
  let strings = {};
  let snapshot = null;
  let receivedAt = 0;
  let eventSource = null;
  let lastEventAt = 0;
  let lostTimer = 0;
  let activeTab = "now";
  let searchTimer = 0;
  let searchLoaded = false;
  let searchSequence = 0;
  // Where this phone may request songs from. "" is the library.
  let sources = [];
  let sourceID = "";
  let libraryAllowed = true;
  let youTubeAllowed = false;
  let guestAccess = "";
  let openPlaylist = null;
  let browsed = null;
  let queueSignature = "";
  let lyricsSignature = "";
  let showRoman = localStorage.getItem(romanKey) !== "off";
  let activeLyric = -2;
  let lyricsSong = null;
  let followTimer = 0;
  let lyricKeyboardFocus = false;
  let fillFrame = 0;
  let bannerTimer = 0;
  let toastTimer = 0;
  const liveTimers = { polite: 0, assertive: 0 };
  const announcedFailedRequests = new Set();
  const lastStepperText = { pitch: null, tempo: null, offset: null };
  const pendingStepperAnnounce = { pitch: false, tempo: false, offset: false };

  let reorder = null;
  let press = null;
  let drag = null;
  let sheetEntry = null;

  let openSheet = null;
  let sheetOpener = null;
  let sheetFocus = null;
  let requestedSong = null;
  let focusActive = false;
  let focusTimer = 0;
  let focusWake = null;

  let codeBusy = false;
  let codeError = false;
  let codeLockedUntil = 0;
  let codeLockTimer = 0;

  let micSession = null;
  let micPhase = "idle";
  let micMessage = null;
  let micFailed = false;
  let localPeak = 0;
  // Whether the host lets this guest sing.
  let micStatus = "ask";
  let guestMicAccess = "";

  function t(key, vars = {}) {
    let value = strings[key] || key.split(".").pop() || key;
    for (const [name, replacement] of Object.entries(vars)) {
      value = value.replaceAll(`{{${name}}}`, String(replacement));
    }
    return value;
  }

  function tCount(key, count) {
    const plural = `${key}_${new Intl.PluralRules(document.documentElement.lang).select(count)}`;
    return t(strings[plural] ? plural : `${key}_other`, { count });
  }

  function fmtTime(ms) {
    if (!Number.isFinite(ms) || ms < 0) ms = 0;
    const total = Math.floor(ms / 1000);
    const minutes = Math.floor(total / 60);
    return `${minutes}:${String(total % 60).padStart(2, "0")}`;
  }

  function hasControls() {
    return document.body.classList.contains("trusted") || document.body.classList.contains("guest-control");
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
      els.banner.textContent = "";
      els.banner.hidden = true;
      return;
    }
    els.banner.textContent = message;
    els.banner.hidden = false;
    announceStatus(message, { priority: "assertive" });
    if (transient) {
      bannerTimer = setTimeout(() => {
        els.banner.textContent = "";
        els.banner.hidden = true;
      }, 5000);
    }
  }

  function showToast(message) {
    clearTimeout(toastTimer);
    els.toast.textContent = message;
    els.toast.classList.add("show");
    toastTimer = setTimeout(() => els.toast.classList.remove("show"), 2200);
  }

  function announceStatus(message, options = {}) {
    const text = String(message || "").trim();
    if (!text) return;
    const key = options.priority === "assertive" || options.assertive ? "assertive" : "polite";
    const node = key === "assertive" ? els.liveAlert : els.liveStatus;
    if (!node) return;
    clearTimeout(liveTimers[key]);
    if (node.textContent === text) {
      node.textContent = "";
      liveTimers[key] = setTimeout(() => {
        liveTimers[key] = 0;
        node.textContent = text;
      }, 50);
    } else {
      node.textContent = text;
    }
  }

  const defaultFocusable = 'button:not(:disabled), [href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])';

  function isFocusable(node) {
    if (!node || !node.isConnected || node.disabled || node.hidden) return false;
    if (node.closest("[hidden], [inert], [aria-hidden='true']")) return false;
    if (node.tabIndex < 0 && !node.hasAttribute("tabindex")) return false;
    if (node.classList?.contains("sr-only")) return true;
    if (typeof node.checkVisibility === "function") return node.checkVisibility({ visibilityProperty: true });
    return node.getClientRects().length > 0;
  }

  function isInView(node) {
    if (node.classList?.contains("sr-only")) return true;
    const rect = node.getBoundingClientRect();
    if (!rect.width && !rect.height) return true;
    return rect.top >= 0 && rect.left >= 0 && rect.bottom <= window.innerHeight && rect.right <= window.innerWidth;
  }

  function focusElement(node) {
    if (!isFocusable(node)) return false;
    node.focus(isInView(node) ? { preventScroll: true } : undefined);
    return document.activeElement === node;
  }

  function focusableIn(container, selector = defaultFocusable) {
    if (!container) return [];
    return [...container.querySelectorAll(selector)].filter(isFocusable);
  }

  function activeTabButton() {
    return document.querySelector('.seg button[aria-current="page"]');
  }

  function panelFallback(tab = activeTab) {
    return [$(`panel-${tab}-heading`), activeTabButton];
  }

  function focusFirst(targets) {
    const list = Array.isArray(targets) ? targets : [targets];
    for (const target of list) {
      const resolved = typeof target === "function" ? target() : target;
      if (focusElement(resolved)) return true;
    }
    return false;
  }

  function captureFocus(container, { selector = defaultFocusable, itemSelector = "[data-id]", itemAttr = "data-id", fallback = [] } = {}) {
    const active = document.activeElement;
    if (!container || !active || active === document.body || !container.contains(active)) {
      return { active: false, restore: () => false };
    }
    const before = focusableIn(container, selector);
    const index = Math.max(0, before.indexOf(active));
    const itemValue = itemSelector ? active.closest(itemSelector)?.getAttribute(itemAttr) || "" : "";
    const fallbacks = Array.isArray(fallback) ? fallback : [fallback];
    return {
      active: true,
      restore(preferred = []) {
        const preferredList = (Array.isArray(preferred) ? preferred : [preferred]).filter(Boolean);
        for (const target of preferredList) {
          if (focusElement(target)) return true;
        }
        if (!preferredList.length && document.activeElement === active && isFocusable(active)) return true;
        if (itemValue) {
          const sameRow = container.querySelector(`[${itemAttr}="${CSS.escape(itemValue)}"]`);
          const sameTarget = sameRow && (sameRow.matches(selector) && isFocusable(sameRow) ? sameRow : focusableIn(sameRow, selector)[0]);
          if (focusElement(sameTarget)) return true;
        }
        const after = focusableIn(container, selector);
        if (after.length) {
          for (let i = Math.min(index, after.length - 1); i < after.length; i += 1) {
            if (focusElement(after[i])) return true;
          }
          for (let i = Math.min(index - 1, after.length - 1); i >= 0; i -= 1) {
            if (focusElement(after[i])) return true;
          }
        }
        return focusFirst(fallbacks);
      },
    };
  }

  function setHiddenPreservingFocus(node, hidden, fallback) {
    if (hidden && node && (document.activeElement === node || node.contains(document.activeElement))) {
      focusFirst(fallback);
    }
    node.hidden = hidden;
  }

  function stepperAction(kind, promise) {
    pendingStepperAnnounce[kind] = true;
    action(promise.catch((error) => {
      pendingStepperAnnounce[kind] = false;
      throw error;
    }));
  }

  // States a host reaches in normal use read as plain sentences.
  const errorMessages = {
    queueEmpty: "phone.lastSong", noTrack: "phone.nothingPlaying",
    source: "phone.sourceUnavailable", unavailable: "catalog.streaming.refusalReason.unavailable", requestsFull: "phone.requestsFull", youtubeLink: "phone.linkVideo",
  };

  async function parseError(response) {
    try {
      const data = await response.json();
      if (errorMessages[data.error]) {
        const error = new Error(t(errorMessages[data.error]));
        error.localized = true;
        error.code = data.error;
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
      if (response.status === 401 && pairedOnly) {
        if (guestPage) showConnect();
        else showBanner(t("phone.noToken"));
      }
      throw await parseError(response);
    }
    return response.json().catch(() => ({}));
  }

  function action(promise) {
    promise.catch((error) => showBanner(error.localized ? error.message : t("phone.failed", { message: error.message }), true));
  }

  // The page follows the browser's language list, matched against the app's locales.
  function pickLanguage(codes) {
    const byLower = new Map(codes.map((code) => [code.toLowerCase(), code]));
    for (const tag of navigator.languages?.length ? navigator.languages : [navigator.language || ""]) {
      const lower = tag.toLowerCase();
      if (byLower.has(lower)) return byLower.get(lower);
      const base = lower.split("-")[0];
      if (base === "zh") return /hant|-tw|-hk|-mo/.test(lower) ? "zh-TW" : "zh-CN";
      if (byLower.has(base)) return byLower.get(base);
      const regional = codes.find((code) => code.toLowerCase().startsWith(`${base}-`));
      if (regional) return regional;
    }
    return "en";
  }

  async function fetchI18n(language) {
    const response = await fetch(`api/i18n?lang=${encodeURIComponent(language)}`);
    return response.ok ? response.json() : null;
  }

  async function loadI18n() {
    let data = await fetchI18n("en");
    if (!data) return;
    const wanted = pickLanguage((data.languages || []).map((language) => language.code));
    if (wanted !== "en") data = (await fetchI18n(wanted)) || data;
    strings = data.strings || {};
    document.documentElement.lang = data.language || "en";
    applyStaticI18n();
  }

  function applyStaticI18n() {
    document.querySelectorAll("[data-i18n]").forEach((node) => { node.textContent = t(node.dataset.i18n); });
    document.querySelectorAll("[data-i18n-aria-label]").forEach((node) => { node.setAttribute("aria-label", t(node.dataset.i18nAriaLabel)); });
    els.seek.setAttribute("aria-label", t("player.seek"));
    els.next.setAttribute("aria-label", t("player.next"));
    els.queueNext.setAttribute("aria-label", t("player.next"));
    els.miniNext.setAttribute("aria-label", t("player.next"));
    render();
  }

  function pair(payload) {
    return fetch("api/pair", { method: "POST", headers: { "Content-Type": "application/json", "X-OpenKara-Phone": "1" }, body: JSON.stringify(payload) });
  }

  async function pairIfNeeded() {
    if (pairingToken) {
      history.replaceState(null, "", location.pathname);
      const response = await pair({ token: pairingToken });
      // A guest link from an ended session falls through to the code screen.
      if (response.status === 401 && guestPage) return false;
      if (!response.ok) throw await parseError(response);
      return true;
    }
    const response = await fetch("api/state");
    return response.ok;
  }

  function connected() {
    const fromConnect = !els.connect.hidden;
    clearTimeout(codeLockTimer);
    codeLockTimer = 0;
    if (guestPage) localStorage.setItem(pairedKey, "1");
    els.connect.hidden = true;
    els.shell.hidden = false;
    connectEvents();
    if (fromConnect) {
      const target = document.querySelector('.seg button[aria-current="page"]')
        || $(`panel-${activeTab}-heading`)
        || els.panelNowHeading;
      focusElement(target);
      announceStatus(t("phone.connect.connected"));
    }
  }

  function showConnect() {
    eventSource?.close();
    eventSource = null;
    cancelLostReport();
    hideSheet();
    if (focusActive) exitFocus();
    clearPress();
    endDrag(false);
    showBanner(null);
    const ended = localStorage.getItem(pairedKey) === "1";
    els.connectTitle.dataset.i18n = ended ? "phone.connect.endedTitle" : "phone.connect.title";
    els.connectBody.dataset.i18n = ended ? "phone.connect.endedBody" : "phone.connect.body";
    els.connectTitle.textContent = t(els.connectTitle.dataset.i18n);
    els.connectBody.textContent = t(els.connectBody.dataset.i18n);
    els.shell.hidden = true;
    els.connect.hidden = false;
    renderCode();
    els.code.focus();
  }

  function renderCode() {
    const value = els.code.value;
    const activeIndex = value.length < 4 ? value.length : 3;
    els.codeCells.classList.toggle("error", codeError);
    els.codeCells.querySelectorAll("span").forEach((cell, index) => {
      cell.textContent = value[index] || "";
      cell.classList.toggle("active", !codeBusy && index === activeIndex);
    });
    if (els.connectSubmit) {
      els.connectSubmit.setAttribute("aria-disabled", codeBusy ? "true" : "false");
    }
    els.connectStatus.textContent = codeBusy ? t("phone.mic.message.connecting") : "";
  }

  function showCodeError(message) {
    els.connectError.querySelector("span").textContent = message;
    els.connectError.hidden = !message;
    els.code.setAttribute("aria-invalid", message ? "true" : "false");
    if (message) {
      els.code.setAttribute("aria-describedby", "connect-error");
      announceStatus(message, { priority: "assertive" });
    } else {
      els.code.removeAttribute("aria-describedby");
    }
  }

  function codeFailed(message, { clear = true } = {}) {
    showCodeError(message);
    codeError = true;
    if (clear) els.code.value = "";
    renderCode();
    if (!focusElement(els.code)) els.code.focus();
  }

  // Code pairing is locked for everyone after too many wrong codes.
  function lockCode(seconds) {
    clearTimeout(codeLockTimer);
    codeLockedUntil = Date.now() + seconds * 1000;
    codeFailed(tCount("phone.connect.tooManyTries", seconds));
    codeLockTimer = setTimeout(() => {
      codeLockTimer = 0;
      codeLockedUntil = 0;
      codeError = false;
      showCodeError("");
      renderCode();
      announceStatus(els.connectBody.textContent || t("phone.connect.body"));
    }, seconds * 1000);
  }

  async function submitCode() {
    if (codeBusy || Date.now() < codeLockedUntil) return;
    if (els.code.value.length !== 4) {
      codeFailed(t("phone.connect.incomplete"), { clear: false });
      return;
    }
    codeBusy = true;
    showCodeError("");
    renderCode();
    try {
      const response = await pair({ code: els.code.value });
      if (response.ok) {
        els.code.value = "";
        connected();
        return;
      }
      const error = await response.json().catch(() => ({}));
      if (error.error === "wrongCode") codeFailed(t("phone.connect.wrongCode"));
      else if (error.error === "tooManyTries") lockCode(Number(response.headers.get("Retry-After")));
      else codeFailed(t("phone.failed", { message: error.message || error.error || response.statusText }));
    } catch (error) {
      codeFailed(t("phone.failed", { message: error.message }));
    } finally {
      codeBusy = false;
      renderCode();
    }
  }

  // A drop is mentioned once it outlasts lostNoticeMS with the page in view.
  function reportLostSoon() {
    if (!lostTimer && document.visibilityState === "visible") lostTimer = setTimeout(() => showBanner(t("phone.lost")), lostNoticeMS);
  }

  function cancelLostReport() {
    clearTimeout(lostTimer);
    lostTimer = 0;
  }

  function streamAlive() {
    lastEventAt = Date.now();
    cancelLostReport();
    showBanner(null);
  }

  function setPlayIcons(playing) {
    const label = playing ? t("player.pause") : t("player.play");
    for (const button of [els.playPause, els.queuePlay, els.miniPlay]) {
      button.innerHTML = playing ? icons.pause : icons.play;
      button.setAttribute("aria-label", label);
    }
  }

  function applyTick(tick) {
    receivedAt = performance.now();
    streamAlive();
    if (!snapshot) return;
    if (typeof tick.micActive === "boolean") {
      snapshot.micActive = tick.micActive;
    }
    if (snapshot.microphone && typeof tick.micLevel === "number") {
      snapshot.microphone.level = tick.micLevel;
    }
    if (tick.requests) {
      for (const { id, percent } of tick.requests) {
        const request = snapshot.requests.find((item) => item.id === id);
        if (request) request.percent = percent;
      }
      renderPreparing();
      markResults();
    }
    if (snapshot.now && tick.hasNow) {
      const playingChanged = snapshot.now.playing !== tick.playing;
      const tempoChanged = snapshot.now.tempo !== tick.tempo;
      snapshot.now.positionMs = tick.positionMs;
      snapshot.now.playing = tick.playing;
      snapshot.now.tempo = tick.tempo;
      if (playingChanged) setPlayIcons(snapshot.now.playing);
      if (tempoChanged) renderStepperValues();
      renderClock();
    }
  }

  function connectEvents() {
    if (eventSource) eventSource.close();
    eventSource = new EventSource("api/events");
    eventSource.onmessage = (event) => {
      snapshot = JSON.parse(event.data);
      document.body.classList.toggle("trusted", snapshot.guest === false);
      document.body.classList.toggle("guest-control", snapshot.guest && snapshot.guestFullControl);
      receivedAt = performance.now();
      streamAlive();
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
    if (snapshot) {
      renderLyrics();
      if (snapshot.now) updateLyricActive(currentPosition());
      renderQueue();
    }
    reportLostSoon();
    // The browser stops retrying when the server refuses the stream, as it
    // does after the host ends the guest session.
    if (guestPage && eventSource?.readyState === EventSource.CLOSED) void checkSession();
  }

  // Phones drop or freeze the stream of a page in the background. An idle
  // stream is silent too, so a quiet one is simply replaced.
  function reconnectOnReturn() {
    if (!snapshot || els.shell.hidden) return;
    if (eventSource?.readyState === EventSource.OPEN && Date.now() - lastEventAt < staleStreamMS) return;
    // Guest controls wait for the fresh snapshot, as after any drop.
    document.body.classList.remove("guest-control");
    renderLyrics();
    renderQueue();
    reportLostSoon();
    connectEvents();
  }

  async function checkSession() {
    try {
      if ((await fetch("api/state")).status === 401) showConnect();
    } catch {
      // Still offline: the banner already says so.
    }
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
    clearPress();
    endDrag(false);
    activeTab = tab;
    document.body.dataset.tab = tab;
    els.seg.style.setProperty("--i", String(tabs.indexOf(tab)));
    document.querySelectorAll(".seg button").forEach((button) => {
      if (button.dataset.tab === tab) button.setAttribute("aria-current", "page");
      else button.removeAttribute("aria-current");
    });
    $(`panel-${tab}`).hidden = false;
    const fallback = panelFallback(tab);
    for (const name of tabs) {
      if (name !== tab) setHiddenPreservingFocus($(`panel-${name}`), true, fallback);
    }
    renderMini();
    if (tab === "browse") {
      void loadSources();
      if (!searchLoaded) void runSearch();
    }
    if (tab === "now") requestAnimationFrame(() => { centerActive("auto"); renderClock(); });
    else if (usesDocumentScroll()) window.scrollTo(0, 0);
  }

  function setRangeFill(input) {
    const min = Number(input.min || 0);
    const max = Number(input.max || 1);
    const value = Number(input.value || 0);
    const percent = max > min ? ((value - min) / (max - min)) * 100 : 0;
    input.style.setProperty("--fill-width", `${Math.max(0, Math.min(100, percent))}%`);
  }

  function percent(value) { return `${Math.round((value || 0) * 100)}%`; }

  function syncRangeControl(input) {
    setRangeFill(input);
    const text = percent(Number(input.value));
    input.setAttribute("aria-valuetext", text);
    const label = $(`${input.id}-value`);
    if (label) label.textContent = text;
  }

  function setRange(input, value) {
    if (document.activeElement !== input) {
      input.value = String(value ?? 0);
      syncRangeControl(input);
    }
  }

  function setCover(image, songId, cover = `api/art/${encodeURIComponent(songId)}`) {
    if (image.dataset.cover === cover) return;
    image.dataset.cover = cover;
    image.removeAttribute("src");
    image.onerror = () => image.removeAttribute("src");
    image.src = cover;
  }

  function renderStepperValues() {
    const now = snapshot?.now;
    if (!now) return;
    const pitchText = now.pitch > 0 ? `+${now.pitch}` : String(now.pitch);
    els.pitchValue.textContent = pitchText;
    setHiddenPreservingFocus(els.pitchReset, !now.pitch, els.pitchDown);
    if (pitchText !== lastStepperText.pitch) {
      if (lastStepperText.pitch !== null && pendingStepperAnnounce.pitch) {
        announceStatus(`${t("player.key")}: ${pitchText}`);
        pendingStepperAnnounce.pitch = false;
      }
      lastStepperText.pitch = pitchText;
    }
    const tempoText = `${(now.tempo || 1).toFixed(2)}×`;
    els.tempoValue.textContent = tempoText;
    setHiddenPreservingFocus(els.tempoReset, Math.abs((now.tempo || 1) - 1) < 0.005, els.tempoDown);
    if (tempoText !== lastStepperText.tempo) {
      if (lastStepperText.tempo !== null && pendingStepperAnnounce.tempo) {
        announceStatus(`${t("player.tempo")}: ${tempoText}`);
        pendingStepperAnnounce.tempo = false;
      }
      lastStepperText.tempo = tempoText;
    }
  }

  function syncSeek() {
    setRangeFill(els.seek);
    els.seek.setAttribute("aria-valuetext", `${fmtTime(Number(els.seek.value))} / ${fmtTime(Number(els.seek.max))}`);
  }

  // The Lyrics and Queue tabs have their own player.
  function renderMini() {
    const hide = !snapshot?.now || (activeTab !== "browse" && activeTab !== "mic");
    setHiddenPreservingFocus(els.mini, hide, panelFallback());
    document.body.classList.toggle("has-mini", !els.mini.hidden);
  }

  function renderNow() {
    const now = snapshot?.now || null;
    const nowFallback = [els.panelNowHeading, activeTabButton];
    els.emptyNow.hidden = !!now;
    setHiddenPreservingFocus(els.songRow, !now, nowFallback);
    setHiddenPreservingFocus(els.lyricsList, !now, nowFallback);
    setHiddenPreservingFocus(els.dock, !now && hasControls(), nowFallback);
    els.bar.hidden = !now;
    els.dockInfo.hidden = !now;
    setHiddenPreservingFocus(els.queueNow, !now, [els.panelQueueHeading, activeTabButton]);
    renderMini();
    if (!now) {
      if (openSheet === els.soundSheet) hideSheet();
      if (focusActive) exitFocus();
      return;
    }
    els.nowTitle.textContent = now.title || "";
    els.nowArtist.textContent = now.artist || t("common.unknownArtist");
    els.queueNowTitle.textContent = now.title || "";
    els.miniTitle.textContent = now.title || "";
    els.miniArtist.textContent = now.artist || t("common.unknownArtist");
    els.miniOpen.setAttribute("aria-label", [now.title, now.artist, t("phone.lyrics")].filter(Boolean).join(" "));
    setCover(els.miniArt, now.songId, now.cover);
    setCover(els.nowArt, now.songId, now.cover);
    setCover(els.queueArt, now.songId, now.cover);
    const duration = Math.max(now.durationMs || 0, 1);
    els.seek.max = String(duration);
    if (document.activeElement !== els.seek) {
      els.seek.value = String(Math.min(currentPosition(), duration));
      syncSeek();
    }
    setPlayIcons(now.playing);
    setRange(els.volume, now.volume);
    setHiddenPreservingFocus(els.stemControls, !now.stems, [els.volume, els.soundTitle]);
    setRange(els.vocals, now.vocals);
    setRange(els.accompaniment, now.accompaniment);
    renderStepperValues();
    renderClock();
  }

  function renderClock() {
    const now = snapshot?.now;
    if (!now) return;
    const position = currentPosition();
    const duration = now.durationMs || 0;
    const progress = duration ? Math.min(position / duration, 1) : 0;
    if (document.activeElement !== els.seek) {
      els.seek.value = String(Math.min(position, Number(els.seek.max || 1)));
      syncSeek();
    }
    for (const fill of [els.barFill, els.queueFill, els.focusFill, els.miniFill]) fill.style.setProperty("--progress", progress.toFixed(4));
    els.bar.setAttribute("aria-valuemax", String(Math.round(duration / 1000)));
    els.bar.setAttribute("aria-valuenow", String(Math.round(position / 1000)));
    const next = snapshot.queue?.[0];
    if (next) {
      els.dockSub.textContent = t("phone.upNextIn", { time: fmtTime((duration - position) / (now.tempo || 1)) });
      els.dockNext.textContent = [next.title, next.singer].filter(Boolean).join(" · ");
    } else {
      els.dockSub.textContent = duration ? `${fmtTime(position)} / ${fmtTime(duration)}` : fmtTime(position);
      els.dockNext.textContent = "";
    }
    els.dockNext.hidden = !next;
    els.focusTitle.textContent = [now.title, now.artist].filter(Boolean).join(" · ");
    els.focusRemaining.textContent = duration ? `-${fmtTime(duration - position)}` : "";
    updateLyricActive(position);
    paintWords();
  }

  function lyricRows() {
    return snapshot?.lyrics?.lines || [];
  }

  // A positive lyrics offset shows lines and words earlier, as on the stage.
  function lyricRow(line, index, tappable) {
    const row = document.createElement(tappable ? "button" : "p");
    row.className = "lyric-line";
    row.dataset.line = String(index);
    if (tappable) {
      row.type = "button";
      const roman = showRoman ? (line.roman || line.words?.map((word) => word.roman).filter(Boolean).join(" ")) : "";
      row.setAttribute("aria-label", [line.text || t("lyrics.instrumentalBreak"), roman].filter(Boolean).join(" "));
    }
    const span = (className, text) => {
      const node = document.createElement("span");
      node.className = className;
      if (text !== undefined) node.textContent = text;
      return node;
    };
    if (line.words) {
      let group = row;
      for (const word of line.words) {
        if (word.joinsNext && group === row) {
          group = span("syllables");
          row.append(group);
        }
        const hasRoman = Boolean(showRoman && word.roman);
        const node = document.createElement(hasRoman ? "ruby" : "span");
        node.className = "word";
        node.append(span("glyph", word.text));
        if (hasRoman) {
          const rt = document.createElement("rt");
          rt.className = "word-roman";
          rt.textContent = word.roman;
          node.append(rt);
        }
        group.append(node);
        if (!word.joinsNext) group = row;
        if (word.space) row.append(" ");
      }
    } else {
      row.textContent = line.text || "…";
    }
    if (showRoman && line.roman && !line.words?.some((word) => word.roman)) row.append(span("lyric-roman", line.roman));
    return row;
  }

  function renderLyrics() {
    const lyrics = snapshot?.lyrics;
    const lines = lyricRows();
    const tappable = hasControls();
    setHiddenPreservingFocus(els.romanToggle, !lines.some((line) => line.roman || line.words?.some((word) => word.roman)), [els.soundOpen, els.focusEnter, els.panelNowHeading, activeTabButton]);
    els.romanToggle.setAttribute("aria-pressed", String(showRoman));
    const signature = lyrics ? JSON.stringify([lyrics.songId, lyrics.offsetMs, tappable, showRoman, lines]) : "none";
    if (signature === lyricsSignature) return;
    lyricsSignature = signature;
    activeLyric = -2;
    if (lyricsSong !== lyrics?.songId) resumeFollow();
    lyricsSong = lyrics?.songId;
    const focus = captureFocus(els.lyricsList, {
      itemSelector: "[data-line]",
      itemAttr: "data-line",
      fallback: [els.lyricsList, els.focusExit, els.panelNowHeading, activeTabButton],
    });
    const top = els.lyricsList.scrollTop;
    els.lyricsList.textContent = "";
    els.lyricsList.classList.toggle("empty", !lines.length);
    if (lines.length) els.lyricsList.setAttribute("tabindex", "0");
    else els.lyricsList.removeAttribute("tabindex");
    if (!lines.length) {
      const empty = document.createElement("p");
      empty.className = "no-lyrics";
      empty.textContent = t("lyrics.noLyrics");
      els.lyricsList.append(empty);
    } else {
      els.lyricsList.append(...lines.map((line, index) => lyricRow(line, index, tappable)));
      els.lyricsList.scrollTop = top;
    }
    focus.restore();
    setHiddenPreservingFocus(els.lyricsOffset, !lyrics, [els.tempoDown, els.soundTitle]);
    const offset = lyrics?.offsetMs || 0;
    const offsetText = `${offset >= 0 ? "+" : ""}${(offset / 1000).toFixed(1)}s`;
    els.offsetValue.textContent = offsetText;
    setHiddenPreservingFocus(els.offsetReset, !offset, els.offsetDown);
    if (offsetText !== lastStepperText.offset) {
      if (lastStepperText.offset !== null && pendingStepperAnnounce.offset) {
        announceStatus(`${t("phone.lyricsOffset")}: ${offsetText}`);
        pendingStepperAnnounce.offset = false;
      }
      lastStepperText.offset = offsetText;
    }
  }

  function scrollBehavior() { return reducedMotion.matches ? "auto" : "smooth"; }

  function usesDocumentScroll() {
    const overflowY = getComputedStyle(els.lyricsList).overflowY;
    return overflowY === "visible" || overflowY === "clip";
  }

  function centerRow(row, behavior) {
    if (!row) return;
    if (usesDocumentScroll()) {
      if (activeTab !== "now" || els.shell.hidden || openSheet) return;
      const rowBox = row.getBoundingClientRect();
      if (!rowBox.height) return;
      window.scrollTo({
        top: Math.max(0, window.scrollY + rowBox.top - window.innerHeight / 2 + rowBox.height / 2),
        behavior,
      });
      return;
    }
    const listBox = els.lyricsList.getBoundingClientRect();
    if (!listBox.height) return;
    const rowBox = row.getBoundingClientRect();
    els.lyricsList.scrollTo({
      top: els.lyricsList.scrollTop + rowBox.top - listBox.top - listBox.height / 2 + rowBox.height / 2,
      behavior,
    });
  }

  function centerActive(behavior) {
    if (!followTimer && !lyricKeyboardFocus) centerRow(els.lyricsList.querySelector(".lyric-line.active"), behavior);
  }

  // Called for the user's own scrolling only: scroll events would also report
  // the page's centring.
  function pauseFollow() {
    clearTimeout(followTimer);
    followTimer = setTimeout(() => {
      followTimer = 0;
      centerActive(scrollBehavior());
    }, followPauseMS);
  }

  function resumeFollow() {
    clearTimeout(followTimer);
    followTimer = 0;
  }

  function seekToLine(row) {
    const line = lyricRows()[Number(row.dataset.line)];
    resumeFollow();
    centerRow(row, scrollBehavior());
    action(post("api/player", { action: "seek", ms: Math.max(0, line.timeMs - (snapshot.lyrics.offsetMs || 0)) }));
  }

  function lyricPosition(position) { return position + (snapshot.lyrics.offsetMs || 0); }

  function paintWords() {
    cancelAnimationFrame(fillFrame);
    const words = lyricRows()[activeLyric]?.words;
    if (!words || !snapshot.now || activeTab !== "now" || els.shell.hidden || document.visibilityState !== "visible") return;
    const position = lyricPosition(currentPosition());
    els.lyricsList.querySelectorAll(".lyric-line.active .word").forEach((node, index) => {
      const { timeMs, endMs } = words[index];
      const progress = reducedMotion.matches
        ? Number(position >= timeMs)
        : Math.min(1, Math.max(0, (position - timeMs) / Math.max(1, endMs - timeMs)));
      node.style.setProperty("--p", progress.toFixed(3));
      node.classList.toggle("sung", position >= timeMs);
    });
    if (snapshot.now.playing) fillFrame = requestAnimationFrame(paintWords);
  }

  function updateLyricActive(position) {
    const lyrics = snapshot?.lyrics;
    const lines = lyricRows();
    if (!lyrics || !lines.length) return;
    const adjusted = lyricPosition(position);
    let current = -1;
    for (let index = 0; index < lines.length; index += 1) {
      if ((lines[index].timeMs || 0) <= adjusted) current = index;
      else break;
    }
    if (current === activeLyric) return;
    const first = activeLyric === -2;
    activeLyric = current;
    els.lyricsList.querySelectorAll(".lyric-line").forEach((row) => {
      const index = Number(row.dataset.line);
      const isCurrent = index === current;
      row.classList.toggle("active", isCurrent);
      if (isCurrent) row.setAttribute("aria-current", "true");
      else {
        row.removeAttribute("aria-current");
        row.querySelectorAll(".word.sung").forEach((node) => node.classList.remove("sung"));
      }
      row.classList.toggle("past", index < current);
    });
    centerActive(first ? "auto" : scrollBehavior());
  }

  function rowArt(cover) {
    const art = document.createElement("span");
    art.className = "art";
    const placeholder = document.createElement("i");
    placeholder.innerHTML = icons.note;
    art.append(placeholder);
    if (cover) {
      const image = document.createElement("img");
      image.alt = "";
      image.loading = "lazy";
      image.onerror = () => image.remove();
      image.src = cover;
      art.append(image);
    }
    return art;
  }

  function rowMeta(title, artist, extra) {
    const meta = document.createElement("span");
    meta.className = "meta";
    const titleNode = document.createElement("div");
    titleNode.className = "title";
    titleNode.textContent = title || "";
    const sub = document.createElement("div");
    sub.className = "sub";
    sub.textContent = [artist || t("common.unknownArtist"), extra].filter(Boolean).join(" · ");
    meta.append(titleNode, sub);
    return meta;
  }

  function iconButton(label, icon, className, onClick) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = `round ${className || ""}`;
    button.setAttribute("aria-label", label);
    button.innerHTML = icon;
    button.addEventListener("click", onClick);
    return button;
  }

  // A source's queue entries are named like the server's StreamingQueueID.
  function streamID(source, track) { return source === "youtube" ? `yt:${track}` : `stream:${source}:${encodeURIComponent(track)}`; }

  function resultRow(song) {
    durations.set(song.librarySongId || (song.sourceId ? streamID(song.sourceId, song.id) : song.id), song.durationMs || 0);
    const row = document.createElement("li");
    row.className = "item";
    row.song = song;
    const meta = rowMeta(song.title, song.artist, song.durationMs ? fmtTime(song.durationMs) : "");
    const note = song.sourceId && (song.librarySongId ? "catalog.streaming.statusImported" : !song.available && "catalog.streaming.refusalReason.unavailable");
    if (note) {
      const line = document.createElement("div");
      line.className = "note";
      line.textContent = t(note);
      meta.append(line);
    }
    const slot = document.createElement("span");
    slot.className = "slot";
    row.append(rowArt(song.cover), meta, slot);
    return row;
  }

  function renderResults(results) {
    els.results.textContent = "";
    els.results.append(...results.map(resultRow));
    markResults();
  }

  // A song that is queued or being prepared shows that instead of its button.
  function markResults() {
    const focus = captureFocus(els.results, { fallback: [els.search] });
    const queued = new Set((snapshot?.queue || []).map((item) => item.songId));
    const requests = snapshot?.requests || [];
    els.results.querySelectorAll(".item").forEach((row) => {
      const song = row.song;
      const slot = row.querySelector(".slot");
      const online = Boolean(song.sourceId);
      const request = requests.find((item) => item.status !== "failed" &&
        ((online && item.sourceId === song.sourceId && item.trackId === song.id) ||
          (item.songId && item.songId === (online ? song.librarySongId : song.id))));
      // Remembered so the row reads as queued once an imported song is.
      if (online && request?.songId) song.librarySongId = request.songId;
      const inQueue = online
        ? queued.has(song.librarySongId) || queued.has(streamID(song.sourceId, song.id))
        : queued.has(song.id);
      let state = "add";
      if (request) state = "preparing";
      else if (inQueue) state = "queued";
      else if (online && !song.available) state = "none";
      if (state === "preparing") {
        const text = requestStatus(request);
        if (slot.dataset.state === state) {
          setLiveText(slot.firstChild, text);
          return;
        }
        const badge = document.createElement("span");
        badge.className = "badge";
        badge.textContent = text;
        slot.replaceChildren(badge);
      } else if (slot.dataset.state === state) {
        return;
      } else if (state === "queued") {
        const badge = document.createElement("span");
        badge.className = "queued";
        badge.innerHTML = `${icons.check}${t("phone.queued")}`;
        slot.replaceChildren(badge);
      } else if (state === "add") {
        slot.replaceChildren(iconButton(t("phone.requestNamed", { title: song.title }), icons.plus, "accent", () => openRequest(song)));
      } else {
        slot.replaceChildren();
      }
      slot.dataset.state = state;
    });
    focus.restore();
  }

  function sourceName() { return sources.find((source) => source.id === sourceID)?.name || ""; }

  const youTubeLink = /^(https?:\/\/)?((www|m|music)\.)?(youtube\.com|youtu\.be)\//i;

  async function runSearch() {
    const sequence = ++searchSequence;
    const query = els.search.value.trim();
    searchLoaded = true;
    if (query) openPlaylist = null;
    els.playlistHead.hidden = !openPlaylist;
    els.results.querySelector(".load-more")?.remove();
    if (youTubeAllowed && youTubeLink.test(query)) {
      const link = /^https?:/i.test(query) ? query : `https://${query}`;
      return loadTracks(sequence, { path: "api/youtube", params: { url: link }, source: "youtube", empty: "" });
    }
    if (!sourceID && !libraryAllowed) {
      renderResults([]);
      els.searchStatus.textContent = t(youTubeAllowed ? "phone.linkVideo" : "phone.noSources");
      return;
    }
    if (!sourceID) {
      return loadTracks(sequence, { path: "api/search", params: { q: query }, source: "", empty: t("phone.libraryEmpty") });
    }
    if (query) {
      return loadTracks(sequence, { path: "api/sources/search", params: { source: sourceID, q: query }, source: sourceID, empty: t("catalog.streaming.resultsEmpty", { query }) });
    }
    if (openPlaylist) {
      els.playlistTitle.textContent = openPlaylist.name;
      return loadTracks(sequence, { path: "api/sources/playlist", params: { source: sourceID, id: openPlaylist.id }, source: sourceID, empty: t("catalog.streaming.playlistTracksEmpty") });
    }
    return browseSource(sequence);
  }

  // One page of songs; a cursor appends to the pages shown.
  async function loadTracks(sequence, list, cursor = "") {
    if (!cursor) els.searchStatus.textContent = t("common.loading");
    try {
      const response = await fetch(`${list.path}?${new URLSearchParams(cursor ? { ...list.params, cursor } : list.params)}`);
      if (!response.ok) throw await parseError(response);
      const data = await response.json();
      if (sequence !== searchSequence) return;
      const rows = (data.results || data.tracks).map((track) => (list.source ? { ...track, sourceId: list.source } : track));
      const wasLoadMore = Boolean(document.activeElement?.closest(".load-more") && els.results.contains(document.activeElement));
      const focus = captureFocus(els.results, { fallback: [els.search] });
      els.results.querySelector(".load-more")?.remove();
      let newRows = [];
      if (cursor) {
        newRows = rows.map(resultRow);
        els.results.append(...newRows);
        markResults();
      } else {
        renderResults(rows);
      }
      if (data.nextCursor) els.results.append(loadMoreRow(() => loadTracks(sequence, list, data.nextCursor)));
      els.searchStatus.textContent = els.results.childElementCount ? "" : list.empty;
      if (wasLoadMore) {
        const preferred = [...newRows.map((row) => row.querySelector("button")).filter(Boolean), els.results.querySelector(".load-more button")];
        focus.restore(preferred);
      } else {
        focus.restore();
      }
    } catch (error) {
      if (sequence !== searchSequence) return;
      const message = error.localized ? error.message : t("catalog.streaming.loadFailed");
      if (cursor) {
        // The status line is above the pages the user has scrolled past.
        showBanner(message, true);
        els.results.querySelector(".load-more button")?.removeAttribute("aria-disabled");
      } else {
        renderResults([]);
        els.searchStatus.textContent = message;
      }
      if (error.code === "source") void loadSources();
    }
  }

  // A source opens with its playlists. They are kept while the source stays
  // selected, so going back to them is instant.
  async function browseSource(sequence, cursor = "") {
    const source = sourceID;
    if (!cursor && browsed) {
      renderShelves({ scroll: browsed.scroll });
      return;
    }
    if (!cursor) {
      renderResults([]);
      els.searchStatus.textContent = t("common.loading");
    }
    try {
      const response = await fetch(`api/sources/playlists?${new URLSearchParams({ source, cursor })}`);
      // Without playlists, or signed out of them, the source can still search.
      const data = response.status === 404 ? { playlists: [] } : response.ok ? await response.json() : null;
      if (!data) throw await parseError(response);
      if (sequence !== searchSequence) return;
      const scroll = cursor ? els.results.scrollTop : 0;
      const firstNewIndex = cursor && browsed ? browsed.playlists.length : undefined;
      browsed = { playlists: [...(cursor ? browsed.playlists : []), ...data.playlists], cursor: data.nextCursor || "", scroll };
      renderShelves({ firstNewIndex, scroll });
    } catch {
      if (sequence !== searchSequence) return;
      if (cursor) {
        showBanner(t("catalog.streaming.loadFailed"), true);
        els.results.querySelector(".load-more button")?.removeAttribute("aria-disabled");
      } else {
        els.searchStatus.textContent = t("catalog.streaming.loadFailed");
      }
    }
  }

  function renderShelves({ firstNewIndex, scroll } = {}) {
    const wasLoadMore = Boolean(document.activeElement?.closest(".load-more") && els.results.contains(document.activeElement));
    const focus = captureFocus(els.results, { fallback: [els.search] });
    els.searchStatus.textContent = "";
    const { playlists, cursor } = browsed;
    const rows = sections
      .map((section) => [section, playlists.filter((playlist) => (sections.includes(playlist.section) ? playlist.section : "other") === section)])
      .filter(([, items]) => items.length)
      .map(([section, items], _, groups) => shelfRow(groups.length > 1 || section !== "other" ? `sections.${section}` : "playlists", items, groups.length === 1));
    if (!rows.length && !cursor) {
      const empty = document.createElement("li");
      empty.className = "browse-empty";
      empty.textContent = t("phone.browseEmpty", { name: sourceName() });
      rows.push(empty);
    }
    if (cursor) rows.push(loadMoreRow(() => browseSource(searchSequence, cursor)));
    els.results.replaceChildren(...rows);
    if (typeof scroll === "number") els.results.scrollTop = scroll;
    if (wasLoadMore && firstNewIndex !== undefined) {
      const newTile = els.results.querySelector(`.tile[data-index="${firstNewIndex}"]`)
        || [...els.results.querySelectorAll(".tile")].find((tile) => Number(tile.dataset.index) >= firstNewIndex);
      focus.restore([newTile, els.results.querySelector(".load-more button")]);
    } else {
      focus.restore();
    }
  }

  function shelfRow(titleKey, playlists, all) {
    const row = document.createElement("li");
    row.className = all ? "shelf all" : "shelf";
    const title = document.createElement("h2");
    title.textContent = t(`catalog.streaming.${titleKey}`);
    const list = document.createElement("ul");
    list.append(...playlists.map((playlist) => {
      const item = document.createElement("li");
      const tile = document.createElement("button");
      tile.type = "button";
      tile.className = "tile";
      tile.dataset.index = browsed.playlists.indexOf(playlist);
      const name = document.createElement("span");
      name.className = "name";
      name.textContent = playlist.name;
      tile.append(rowArt(playlist.cover), name);
      tile.addEventListener("click", () => {
        browsed.scroll = els.results.scrollTop;
        openPlaylist = playlist;
        renderResults([]);
        void runSearch();
        els.playlistTitle.focus({ preventScroll: true });
      });
      item.append(tile);
      return item;
    }));
    row.append(title, list);
    return row;
  }

  function loadMoreRow(load) {
    const row = document.createElement("li");
    row.className = "load-more";
    const button = document.createElement("button");
    button.type = "button";
    button.className = "pill outline wide";
    button.textContent = t("phone.loadMore");
    button.addEventListener("click", () => {
      if (button.getAttribute("aria-disabled") === "true") return;
      button.setAttribute("aria-disabled", "true");
      void load();
    });
    row.append(button);
    return row;
  }

  function selectSource(id) {
    sourceID = id;
    openPlaylist = null;
    browsed = null;
    els.results.textContent = "";
    void runSearch();
  }

  async function loadSources() {
    try {
      const response = await fetch("api/sources");
      if (!response.ok) return;
      const data = await response.json();
      const changed = data.library !== libraryAllowed || data.youtube !== youTubeAllowed;
      sources = data.sources;
      libraryAllowed = data.library;
      youTubeAllowed = data.youtube;
      els.linkHint.hidden = !youTubeAllowed;
      renderChips(changed);
    } catch {
      // Offline: the banner already says so, and the next visit reloads.
    }
  }

  function renderChips(changed) {
    const choices = [...(libraryAllowed ? [{ id: "", name: t("globalSearch.library") }] : []), ...sources];
    els.chips.hidden = choices.length < 2;
    if (choices.length && !choices.some((choice) => choice.id === sourceID)) selectSource(choices[0].id);
    else if (!choices.length && sourceID) selectSource("");
    else if (changed && searchLoaded) void runSearch();
    const signature = JSON.stringify(choices);
    if (els.chips.dataset.signature === signature) return;
    els.chips.dataset.signature = signature;
    els.chips.replaceChildren(...choices.map(({ id, name }) => {
      const chip = document.createElement("label");
      chip.className = "chip";
      const input = document.createElement("input");
      input.type = "radio";
      input.name = "source";
      input.value = id;
      input.checked = id === sourceID;
      input.addEventListener("change", () => selectSource(id));
      const text = document.createElement("span");
      text.textContent = name;
      chip.append(input, text);
      return chip;
    }));
  }

  // Follows what the host lets this phone use.
  function syncGuestAccess() {
    if (!snapshot) return;
    const access = JSON.stringify([snapshot.guest, snapshot.guestSources]);
    if (access !== guestAccess) {
      const first = !guestAccess;
      guestAccess = access;
      if (requestedSong && !first && snapshot.guest && !(snapshot.guestSources || []).includes(requestedSong.sourceId || "library")) hideSheet();
      if (!first || activeTab === "browse") void loadSources();
    }
    if (!snapshot.guest) {
      document.body.classList.remove("guest-mic");
      return;
    }
    if (snapshot.guestMic === "off") {
      const micTab = document.querySelector('.seg button[data-tab="mic"]');
      const micTabFocused = document.activeElement === micTab;
      if (activeTab === "mic") setTab("now");
      if (micTabFocused) focusFirst([activeTabButton, els.panelNowHeading]);
    }
    document.body.classList.toggle("guest-mic", snapshot.guestMic !== "off");
    const micAccess = `${snapshot.guestMic} ${snapshot.micRevision}`;
    if (micAccess !== guestMicAccess) {
      guestMicAccess = micAccess;
      void loadMicStatus();
    }
  }

  async function loadMicStatus() {
    const response = await fetch("api/mic").catch(() => null);
    if (!response?.ok) return;
    const { status } = await response.json();
    if (status === "allowed" && micStatus === "waiting" && activeTab !== "mic") showToast(t("phone.mic.start"));
    micStatus = status;
    renderMic();
  }

  function requestStatus(request) {
    const { status, percent } = request;
    if (status === "downloading") {
      return percent ? t("catalog.streaming.statusDownloading", { percent }) : t("catalog.streaming.statusDownloadingUnknown");
    }
    if (status === "separating") return t("phone.request.separating", { percent: percent || 0 });
    if (status === "failed") return t("catalog.streaming.statusFailed");
    return t(`phone.request.${status}`);
  }

  function preparingRow(request) {
    const row = document.createElement("li");
    row.className = "item";
    row.dataset.id = request.id;
    const meta = rowMeta(request.title, request.artist, "");
    meta.querySelector(".sub").textContent = request.singer || "";
    meta.querySelector(".sub").hidden = !request.singer;
    const status = document.createElement("div");
    status.className = "status";
    const line = document.createElement("div");
    line.className = "line";
    line.append(document.createElement("i"));
    meta.append(status, line);
    const label = `${t("a11y.dismiss")}: ${request.title}`;
    const dismiss = iconButton(label, icons.close, "plain playback-control", () => action(post("api/requests", { action: "dismiss", id: request.id })));
    row.append(rowArt(request.cover), meta, dismiss);
    return row;
  }

  // Rows are only added, removed and updated in place, so progress neither
  // reloads covers nor takes focus from a button.
  function renderPreparing() {
    const requests = snapshot?.requests || [];
    const focus = captureFocus(els.preparingList, { fallback: [els.preparingHeading, els.panelQueueHeading] });
    els.preparing.hidden = !requests.length;
    const rows = new Map([...els.preparingList.children].map((row) => [row.dataset.id, row]));
    const activeIds = new Set();
    for (const request of requests) {
      activeIds.add(request.id);
      let row = rows.get(request.id);
      rows.delete(request.id);
      if (!row) {
        row = preparingRow(request);
        els.preparingList.append(row);
      }
      const status = row.querySelector(".status");
      const statusText = requestStatus(request);
      setLiveText(status, statusText);
      const failed = request.status === "failed";
      status.classList.toggle("error", failed);
      if (failed) {
        if (!announcedFailedRequests.has(request.id)) {
          announcedFailedRequests.add(request.id);
          announceStatus(`${request.title}: ${statusText}`, { priority: "assertive" });
        }
      } else {
        announcedFailedRequests.delete(request.id);
      }
      const line = row.querySelector(".line");
      line.hidden = request.status !== "downloading" && request.status !== "separating";
      line.firstChild.style.setProperty("--progress", String((request.percent || 0) / 100));
    }
    for (const id of [...announcedFailedRequests]) {
      if (!activeIds.has(id)) announcedFailedRequests.delete(id);
    }
    for (const row of rows.values()) row.remove();
    focus.restore();
  }

  function savedName() { return (localStorage.getItem(singerKey) || "").trim(); }

  // A move shows at once. The server order wins as soon as it changes, or after
  // revertMS when it never does.
  function shownQueue() {
    const queue = snapshot?.queue || [];
    if (!reorder) return queue;
    if (queue.map((item) => item.id).join() !== reorder.from) {
      clearTimeout(reorder.timer);
      reorder = null;
      return queue;
    }
    return reorder.ids.map((id) => queue.find((item) => item.id === id));
  }

  function reorderDelta(ids, id, overId) {
    const from = ids.indexOf(id);
    const to = ids.indexOf(overId);
    return from < 0 || to < 0 ? 0 : to - from;
  }

  function moveEntry(id, delta) {
    const ids = shownQueue().map((item) => item.id);
    const from = ids.indexOf(id);
    if (from < 0 || !delta) return;
    ids.splice(from + delta, 0, ...ids.splice(from, 1));
    clearTimeout(reorder?.timer);
    reorder = {
      ids,
      from: snapshot.queue.map((item) => item.id).join(),
      timer: setTimeout(() => { reorder = null; renderQueue(); }, revertMS),
    };
    renderQueue();
    action(post("api/queue", { action: "move", id, delta }));
  }

  function updateQueueRow(row, item, index, mine, controls) {
    row.querySelector(".n").textContent = String(index + 1);
    const meta = row.querySelector(".meta");
    meta.querySelector(".title").textContent = item.title || "";
    const sub = meta.querySelector(".sub");
    const artist = item.artist || t("common.unknownArtist");
    if (mine && (item.singer || "").toLowerCase() === mine) {
      const singer = document.createElement("span");
      singer.className = "mine";
      singer.textContent = item.singer;
      sub.replaceChildren(`${artist} · `, singer);
    } else {
      sub.textContent = [artist, item.singer || ""].filter(Boolean).join(" · ");
    }
    const existingMore = row.querySelector(".more");
    if (controls) {
      const label = t("settings.library.moreActions", { name: item.title });
      if (existingMore) {
        existingMore.setAttribute("aria-label", label);
      } else {
        row.append(iconButton(label, icons.more, "plain more playback-control", () => openQueueSheet(item.id)));
      }
    } else if (existingMore) {
      existingMore.remove();
    }
  }

  function queueRow(item, index, mine, controls) {
    const row = document.createElement("li");
    row.className = "item";
    row.dataset.id = item.id;
    const number = document.createElement("span");
    number.className = "n";
    row.append(number, rowArt(`api/art/${encodeURIComponent(item.songId)}`), rowMeta(item.title, item.artist, item.singer || ""));
    updateQueueRow(row, item, index, mine, controls);
    return row;
  }

  function renderQueue() {
    const count = snapshot?.queue?.length || 0;
    els.queueBadge.hidden = count === 0;
    els.queueBadge.textContent = String(count);
    const controls = hasControls();
    if (drag) {
      // Rows stay put under the finger; the drop renders what arrived.
      if (!controls) endDrag(false);
      return;
    }
    const queue = shownQueue();
    syncQueueSheet(queue);
    const mine = savedName().toLowerCase();
    const signature = JSON.stringify([queue, mine, controls]);
    if (signature === queueSignature) return;
    queueSignature = signature;
    clearPress();
    const focus = captureFocus(els.queueList, { selector: ".more", fallback: [els.panelQueueHeading] });
    const existing = new Map([...els.queueList.querySelectorAll(":scope > li[data-id]")].map((row) => [row.dataset.id, row]));
    els.queueList.querySelectorAll(":scope > li:not([data-id])").forEach((node) => node.remove());
    if (!queue.length) {
      for (const row of existing.values()) row.remove();
      const empty = document.createElement("li");
      empty.className = "list-status";
      empty.textContent = t("queue.empty");
      els.queueList.append(empty);
      focus.restore();
      return;
    }
    queue.forEach((item, index) => {
      let row = existing.get(item.id);
      existing.delete(item.id);
      if (row) {
        updateQueueRow(row, item, index, mine, controls);
      } else {
        row = queueRow(item, index, mine, controls);
      }
      const currentAt = els.queueList.children[index] || null;
      if (currentAt !== row) els.queueList.insertBefore(row, currentAt);
    });
    for (const row of existing.values()) row.remove();
    focus.restore();
  }

  function openQueueSheet(id) {
    const item = shownQueue().find((entry) => entry.id === id);
    sheetEntry = id;
    els.sheetTitle.textContent = item.title;
    els.sheetMeta.textContent = [item.artist || t("common.unknownArtist"), item.singer].filter(Boolean).join(" · ");
    els.sheetRemove.textContent = t("queue.remove", { title: item.title });
    setCover(els.sheetArt, item.songId);
    syncQueueSheet(shownQueue());
    showSheet(els.queueSheet, els.sheetTitle);
  }

  function syncQueueSheet(queue) {
    if (!sheetEntry) return;
    const index = queue.findIndex((item) => item.id === sheetEntry);
    if (index < 0 || !hasControls()) {
      hideSheet();
      return;
    }
    els.sheetFront.disabled = index === 0;
    els.sheetUp.disabled = index === 0;
    els.sheetDown.disabled = index === queue.length - 1;
  }

  function sheetAction(run) {
    const id = sheetEntry;
    hideSheet();
    run(id);
    focusElement(els.queueList.querySelector(`[data-id="${CSS.escape(id)}"] .more`));
  }

  // Drag to reorder: rest a finger on a row, then move it. A list that is
  // already scrolling never starts a drag.

  function clearPress() {
    clearTimeout(press?.timer);
    press = null;
  }

  function startDrag() {
    const { row, pointerId, y } = press;
    press = null;
    const rows = [...els.queueList.querySelectorAll(".item")];
    const from = rows.indexOf(row);
    drag = { row, rows, pointerId, from, to: from, startY: y, y, startScroll: els.queueList.scrollTop, frame: 0 };
    row.setPointerCapture(pointerId);
    row.classList.add("dragging");
    els.queueList.classList.add("reordering");
    navigator.vibrate?.(12);
    autoScroll();
  }

  function moveDrag() {
    const { row, rows, from } = drag;
    const height = row.offsetHeight;
    const travel = drag.y - drag.startY + els.queueList.scrollTop - drag.startScroll;
    const offset = Math.max(-from * height, Math.min((rows.length - 1 - from) * height, travel));
    const to = from + Math.round(offset / height);
    drag.to = to;
    rows.forEach((other, index) => {
      let shift = 0;
      if (index > from && index <= to) shift = -height;
      if (index < from && index >= to) shift = height;
      other.style.transform = other === row ? `translateY(${offset}px) scale(1.02)` : `translateY(${shift}px)`;
    });
  }

  function autoScroll() {
    const box = els.queueList.getBoundingClientRect();
    const past = Math.min(0, drag.y - box.top - dragEdge) + Math.max(0, drag.y - box.bottom + dragEdge);
    if (past) {
      els.queueList.scrollTop += Math.max(-1, Math.min(1, past / dragEdge)) * 10;
      moveDrag();
    }
    drag.frame = requestAnimationFrame(autoScroll);
  }

  function endDrag(drop) {
    if (!drag) return;
    const { row, rows, to, frame } = drag;
    drag = null;
    cancelAnimationFrame(frame);
    els.queueList.classList.remove("reordering");
    row.classList.remove("dragging");
    for (const other of rows) other.style.transform = "";
    const ids = shownQueue().map((item) => item.id);
    renderQueue();
    if (drop) moveEntry(row.dataset.id, reorderDelta(ids, row.dataset.id, rows[to].dataset.id));
  }

  function bindDrag() {
    els.queueList.addEventListener("pointerdown", (event) => {
      const row = event.target.closest(".item");
      if (!row || drag || !hasControls() || !event.isPrimary || event.button !== 0 || event.target.closest("button")) return;
      clearPress();
      press = { row, pointerId: event.pointerId, x: event.clientX, y: event.clientY, timer: setTimeout(startDrag, holdMS) };
    });
    window.addEventListener("pointermove", (event) => {
      if (drag?.pointerId === event.pointerId) {
        drag.y = event.clientY;
        moveDrag();
      } else if (press?.pointerId === event.pointerId && Math.hypot(event.clientX - press.x, event.clientY - press.y) > holdSlop) {
        clearPress();
      }
    });
    window.addEventListener("pointerup", (event) => {
      if (press?.pointerId === event.pointerId) clearPress();
      if (drag?.pointerId === event.pointerId) endDrag(true);
    });
    window.addEventListener("pointercancel", (event) => {
      if (press?.pointerId === event.pointerId) clearPress();
      if (drag?.pointerId === event.pointerId) endDrag(false);
    });
    els.queueList.addEventListener("scroll", clearPress, { passive: true });
    // A held finger must neither scroll the list nor open the context menu.
    els.queueList.addEventListener("touchmove", (event) => { if (drag) event.preventDefault(); }, { passive: false });
    els.queueList.addEventListener("contextmenu", (event) => event.preventDefault());

    els.sheetFront.addEventListener("click", () => sheetAction((id) => moveEntry(id, -shownQueue().findIndex((item) => item.id === id))));
    els.sheetUp.addEventListener("click", () => sheetAction((id) => moveEntry(id, -1)));
    els.sheetDown.addEventListener("click", () => sheetAction((id) => moveEntry(id, 1)));
    $("queue-sheet-play").addEventListener("click", () => sheetAction((id) => action(post("api/queue", { action: "play", id }))));
    els.sheetRemove.addEventListener("click", () => sheetAction((id) => action(post("api/queue", { action: "remove", id }))));
    $("queue-sheet-cancel").addEventListener("click", hideSheet);
  }

  function setLiveText(node, text) {
    if (node.textContent !== text) node.textContent = text;
  }

  function renderMic() {
    const mic = snapshot?.microphone;
    const live = micPhase === "live";
    els.micToggle.classList.toggle("live", live);
    els.micStage.classList.toggle("live", live);
    els.micToggle.setAttribute("aria-pressed", String(live));
    els.micToggle.setAttribute("aria-label", live ? t("phone.mic.stop") : t("phone.mic.sing"));
    // The browser only opens the microphone on a secure page, and the guest
    // link opens a plain one.
    const gate = !guestPage || live || micPhase === "starting" ? "" : !window.isSecureContext ? "secure" : micStatus === "allowed" ? "" : micStatus;
    els.micToggle.disabled = Boolean(gate);
    els.micGate.hidden = !gate || gate === "waiting";
    if (gate) {
      const asking = gate !== "secure";
      els.micNameField.hidden = !asking;
      els.micGateAction.textContent = t(asking ? "phone.mic.ask" : "phone.mic.secure");
      els.micTitle.textContent = t({ secure: "phone.mic.sing", waiting: "phone.mic.waiting", denied: "phone.mic.deniedTitle" }[gate] || "phone.mic.sing");
      setLiveText(els.micStatus, t({ secure: "phone.mic.secureHint", waiting: "phone.mic.waitingHint" }[gate] || "phone.mic.askHint"));
      els.micStatus.classList.remove("error");
      setLiveText(els.micAlert, "");
      return;
    }
    els.micTitle.textContent = live ? t("phone.mic.singing") : t("phone.mic.start");
    let status = t("phone.mic.ready");
    if (micPhase === "starting") status = t("phone.mic.message.connecting");
    else if (live) status = `${t("phone.mic.tapStop")}\n${t("phone.mic.keepOpen")}`;
    else if (micMessage) status = t(`phone.mic.message.${micMessage}`);
    setLiveText(els.micStatus, status);
    els.micStatus.classList.toggle("error", micFailed);
    setLiveText(els.micAlert, micFailed ? status : "");
    if (mic) {
      setRange(els.micGain, mic.gain);
      setRange(els.micReverb, mic.reverb);
      if (document.activeElement !== els.popFilter) els.popFilter.checked = !!mic.popFilter;
    }
  }

  function render() {
    renderNow();
    renderLyrics();
    if (snapshot?.now) updateLyricActive(currentPosition());
    paintWords();
    renderQueue();
    syncGuestAccess();
    renderPreparing();
    markResults();
    renderMic();
    if (requestedSong) renderTurn();
  }

  // Sheets

  function sheetFallbackContext(opener) {
    if (opener && els.results.contains(opener)) return captureFocus(els.results, { fallback: [els.search] });
    if (opener && els.queueList.contains(opener)) return captureFocus(els.queueList, { selector: ".more", fallback: [els.panelQueueHeading] });
    if (opener && els.preparingList.contains(opener)) return captureFocus(els.preparingList, { fallback: [els.preparingHeading, els.panelQueueHeading] });
    return {
      active: Boolean(opener),
      restore: () => focusElement(opener) || focusElement(document.querySelector('.seg button[aria-current="page"]')),
    };
  }

  function showSheet(sheet, focusTarget) {
    sheetOpener = document.activeElement;
    sheetFocus = sheetFallbackContext(sheetOpener);
    openSheet = sheet;
    sheet.classList.add("open");
    sheet.setAttribute("aria-hidden", "false");
    els.scrim.classList.add("open");
    document.documentElement.classList.add("sheet-open");
    els.shell.inert = true;
    focusTarget.focus({ preventScroll: true });
  }

  function hideSheet() {
    if (!openSheet) return;
    openSheet.classList.remove("open");
    openSheet.setAttribute("aria-hidden", "true");
    els.scrim.classList.remove("open");
    document.documentElement.classList.remove("sheet-open");
    els.shell.inert = false;
    openSheet = null;
    requestedSong = null;
    sheetEntry = null;
    const opener = sheetOpener;
    const fallback = sheetFocus;
    sheetOpener = null;
    sheetFocus = null;
    if (!focusElement(opener)) fallback?.restore();
  }

  function queueEstimate() {
    const queue = snapshot?.queue || [];
    const now = snapshot?.now;
    let ms = now ? Math.max(0, ((now.durationMs || 0) - currentPosition()) / (now.tempo || 1)) : 0;
    for (const item of queue) {
      const duration = durations.get(item.songId);
      if (!duration) return { position: queue.length + 1 };
      ms += duration;
    }
    return { position: queue.length + 1, minutes: Math.round(ms / 60000) };
  }

  function renderTurn() {
    const { position, minutes } = queueEstimate();
    const parts = [t("phone.position", { position })];
    if (minutes >= 1) parts.push(t("phone.wait", { minutes }));
    els.requestTurn.textContent = parts.join(" · ");
  }

  function openRequest(song) {
    requestedSong = song;
    els.requestTitle.textContent = song.title || "";
    els.requestMeta.textContent = [song.artist || t("common.unknownArtist"), song.durationMs && fmtTime(song.durationMs)].filter(Boolean).join(" · ");
    els.requestArt.removeAttribute("src");
    els.requestArt.onerror = () => els.requestArt.removeAttribute("src");
    if (song.cover) els.requestArt.src = song.cover;
    els.singer.value = localStorage.getItem(singerKey) || "";
    renderTurn();
    showSheet(els.requestSheet, els.requestAdd);
  }

  function submitRequest(playNext) {
    const song = requestedSong;
    localStorage.setItem(singerKey, els.singer.value);
    hideSheet();
    const picked = song.sourceId ? { sourceId: song.sourceId, trackId: song.id } : { songId: song.id };
    action(post("api/request", { ...picked, singer: els.singer.value.trim(), playNext }).then(({ preparing }) => {
      showToast(t(preparing ? "phone.preparingNamed" : "phone.requested", { title: song.title }));
    }));
  }

  // Focus mode

  async function holdScreen() {
    if (!navigator.wakeLock || document.visibilityState !== "visible") return null;
    try { return await navigator.wakeLock.request("screen"); } catch { return null; }
  }

  function wakeFocusChrome() {
    document.body.classList.remove("faded");
    clearTimeout(focusTimer);
    focusTimer = setTimeout(() => document.body.classList.add("faded"), 3500);
  }

  function enterFocus() {
    focusActive = true;
    document.body.classList.add("focus");
    wakeFocusChrome();
    els.focusExit.focus({ preventScroll: true });
    document.documentElement.requestFullscreen?.().catch(() => undefined);
    void holdScreen().then((lock) => { focusWake = lock; });
    requestAnimationFrame(() => centerActive("auto"));
  }

  function exitFocus() {
    focusActive = false;
    clearTimeout(focusTimer);
    document.body.classList.remove("focus", "faded");
    if (document.fullscreenElement) document.exitFullscreen().catch(() => undefined);
    void focusWake?.release().catch(() => undefined);
    focusWake = null;
    if (!els.shell.hidden) {
      focusFirst([!els.songRow.hidden && els.focusEnter, els.panelNowHeading, activeTabButton]);
    }
    requestAnimationFrame(() => centerActive("auto"));
  }

  // Microphone

  function stopSinging(message = "stopped", failed = false) {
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
    renderMic();
  }

  async function keepAwake(current) {
    current.wakeLock = await holdScreen();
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
    const socket = new WebSocket(new URL("ws/mic", location.href).href.replace("https:", "wss:"));
    socket.binaryType = "arraybuffer";
    current.socket = socket;
    socket.onopen = () => socket.send(JSON.stringify({ type: "hello", version: 1, sampleRate: current.context.sampleRate, name: savedName() }));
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
        stopSinging(message.reason || "lost", true);
      }
    };
    socket.onclose = () => {
      if (micSession === current) stopSinging("lost", true);
    };
    current.capture.port.onmessage = (event) => {
      localPeak = Math.max(localPeak, event.data.peak || 0);
      // About 40 ms. Sound held up longer than that would arrive too late to use.
      if (current.ready && socket.readyState === WebSocket.OPEN && socket.bufferedAmount < 4096) {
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
    const current = { ...audio, socket: null, ready: false, wakeLock: null };
    micSession = current;
    connectMic(current);
    void keepAwake(current);
  }

  function bindControls() {
    document.querySelectorAll("[data-icon]").forEach((node) => { node.innerHTML = icons[node.dataset.icon]; });
    document.querySelectorAll(".seg button").forEach((button) => button.addEventListener("click", () => setTab(button.dataset.tab)));
    const toggle = () => action(post("api/player", { action: "toggle" }));
    const skip = () => action(post("api/player", { action: "next" }));
    els.playPause.addEventListener("click", toggle);
    els.queuePlay.addEventListener("click", toggle);
    els.next.addEventListener("click", skip);
    els.queueNext.addEventListener("click", skip);
    els.miniPlay.addEventListener("click", toggle);
    els.miniNext.addEventListener("click", skip);
    els.miniOpen.addEventListener("click", () => setTab("now"));
    els.requestOpen.addEventListener("click", () => setTab("browse"));
    bindDrag();

    els.lyricsList.addEventListener("touchmove", pauseFollow, { passive: true });
    els.lyricsList.addEventListener("wheel", pauseFollow, { passive: true });
    const pauseDocumentFollow = () => {
      if (activeTab === "now" && !els.shell.hidden && !openSheet && usesDocumentScroll()) pauseFollow();
    };
    window.addEventListener("touchmove", pauseDocumentFollow, { passive: true });
    window.addEventListener("wheel", pauseDocumentFollow, { passive: true });
    const documentScrollKeys = new Set(["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End"]);
    window.addEventListener("keydown", (event) => {
      if (documentScrollKeys.has(event.key) && !event.target?.closest?.("input, textarea, select, [contenteditable]")) {
        pauseDocumentFollow();
      }
    });
    els.lyricsList.addEventListener("click", (event) => {
      const row = event.target.closest("button.lyric-line");
      if (row && hasControls()) seekToLine(row);
    });
    els.focusEnter.addEventListener("click", enterFocus);
    els.focusExit.addEventListener("click", exitFocus);
    const wakeFocus = () => { if (focusActive) wakeFocusChrome(); };
    document.addEventListener("pointerdown", wakeFocus);
    document.addEventListener("focusin", (event) => {
      wakeFocus();
      lyricKeyboardFocus = Boolean(event.target?.closest?.("button.lyric-line"));
    });
    document.addEventListener("focusout", (event) => {
      if (!event.target?.closest?.("button.lyric-line")) return;
      const next = event.relatedTarget;
      if (next?.closest?.("button.lyric-line")) return;
      lyricKeyboardFocus = false;
    });
    document.addEventListener("fullscreenchange", () => { if (focusActive && !document.fullscreenElement) exitFocus(); });
    window.addEventListener("resize", () => centerActive("auto"));

    els.soundOpen.addEventListener("click", () => showSheet(els.soundSheet, els.soundTitle));
    els.soundDone.addEventListener("click", hideSheet);
    els.scrim.addEventListener("click", hideSheet);
    els.requestCancel.addEventListener("click", hideSheet);
    els.requestAdd.addEventListener("click", () => submitRequest(false));
    els.requestNext.addEventListener("click", () => submitRequest(true));
    document.addEventListener("keydown", (event) => {
      if (event.key === "Escape") {
        if (openSheet) hideSheet();
        else if (focusActive) exitFocus();
        return;
      }
      if (focusActive) wakeFocusChrome();
    });

    const seek = () => action(post("api/player", { action: "seek", ms: Math.round(Number(els.seek.value)) }));
    els.seek.addEventListener("change", seek);
    els.seek.addEventListener("input", syncSeek);
    // Touch keeps the 1 ms step; arrow keys need a distance worth pressing.
    els.seek.addEventListener("keydown", (event) => {
      const direction = { ArrowLeft: -1, ArrowDown: -1, ArrowRight: 1, ArrowUp: 1 }[event.key];
      if (!direction) return;
      event.preventDefault();
      els.seek.value = String(Number(els.seek.value) + direction * 5000);
      syncSeek();
      seek();
    });
    els.volume.addEventListener("change", () => action(post("api/player", { action: "volume", level: Number(els.volume.value) })));
    const sendStems = () => action(post("api/player", { action: "stems", vocals: Number(els.vocals.value), accompaniment: Number(els.accompaniment.value) }));
    els.vocals.addEventListener("change", sendStems);
    els.accompaniment.addEventListener("change", sendStems);
    for (const input of [els.volume, els.vocals, els.accompaniment, els.micGain, els.micReverb]) {
      input.addEventListener("input", () => syncRangeControl(input));
      syncRangeControl(input);
    }

    const pitch = () => snapshot?.now?.pitch || 0;
    els.pitchDown.addEventListener("click", () => stepperAction("pitch", post("api/player", { action: "pitch", semitones: pitch() - 1 })));
    $("pitch-up").addEventListener("click", () => stepperAction("pitch", post("api/player", { action: "pitch", semitones: pitch() + 1 })));
    els.pitchReset.addEventListener("click", () => stepperAction("pitch", post("api/player", { action: "pitch", semitones: 0 })));
    const tempo = () => snapshot?.now?.tempo || 1;
    const tempoStep = (delta) => Math.round((tempo() + delta) * 100) / 100;
    els.tempoDown.addEventListener("click", () => stepperAction("tempo", post("api/player", { action: "tempo", rate: tempoStep(-0.05) })));
    $("tempo-up").addEventListener("click", () => stepperAction("tempo", post("api/player", { action: "tempo", rate: tempoStep(0.05) })));
    els.tempoReset.addEventListener("click", () => stepperAction("tempo", post("api/player", { action: "tempo", rate: 1 })));

    els.offsetDown.addEventListener("click", () => stepperAction("offset", post("api/lyrics/offset", { deltaMs: -500 })));
    $("offset-up").addEventListener("click", () => stepperAction("offset", post("api/lyrics/offset", { deltaMs: 500 })));
    els.offsetReset.addEventListener("click", () => stepperAction("offset", post("api/lyrics/offset", { reset: true, deltaMs: 0 })));

    els.playlistBack.addEventListener("click", () => {
      const opened = browsed.playlists.indexOf(openPlaylist);
      openPlaylist = null;
      void runSearch();
      els.results.querySelector(`[data-index="${opened}"]`)?.focus({ preventScroll: true });
    });
    els.search.addEventListener("input", () => {
      clearTimeout(searchTimer);
      searchTimer = setTimeout(() => { void runSearch(); }, 300);
    });
    els.singer.addEventListener("change", () => localStorage.setItem(singerKey, els.singer.value));

    els.micToggle.addEventListener("click", () => {
      if (micPhase === "live" || micPhase === "starting") stopSinging();
      else void startSinging();
    });
    els.romanToggle.addEventListener("click", () => {
      showRoman = !showRoman;
      renderLyrics();
      renderClock();
      localStorage.setItem(romanKey, showRoman ? "on" : "off");
    });
    els.micName.value = savedName();
    els.micGateAction.addEventListener("click", () => {
      if (!window.isSecureContext) {
        location.href = `https://${location.host}${location.pathname}?tab=mic`;
        return;
      }
      localStorage.setItem(singerKey, els.micName.value);
      action(post("api/mic/request", { name: savedName() }).then(({ status }) => {
        micStatus = status;
        renderMic();
      }));
    });
    const micLevels = () => action(post("api/mic/control", { gain: Number(els.micGain.value), reverb: Number(els.micReverb.value) }));
    els.micGain.addEventListener("change", micLevels);
    els.micReverb.addEventListener("change", micLevels);
    els.popFilter.addEventListener("change", () => action(post("api/mic/control", { popFilter: els.popFilter.checked })));

    els.code.addEventListener("input", () => {
      els.code.value = els.code.value.replace(/\D/g, "").slice(0, 4);
      codeError = false;
      if (Date.now() >= codeLockedUntil) showCodeError("");
      renderCode();
    });
    els.connectForm.addEventListener("submit", (event) => {
      event.preventDefault();
      void submitCode();
    });
  }

  document.addEventListener("visibilitychange", () => {
    cancelLostReport();
    if (document.visibilityState !== "visible") return;
    reconnectOnReturn();
    paintWords();
    if (micSession) void keepAwake(micSession);
    if (focusActive) void holdScreen().then((lock) => { focusWake = lock; });
  });

  setInterval(renderClock, 250);
  setInterval(() => {
    localPeak *= 0.88;
    const serverLevel = snapshot?.microphone?.level || 0;
    const level = Math.max(serverLevel, Math.min(1, localPeak * 1.8));
    els.micMeter.style.setProperty("--level", level.toFixed(2));
  }, 100);

  bindControls();
  setTab(new URLSearchParams(location.search).get("tab") === "mic" ? "mic" : "now");
  void (async () => {
    await loadI18n();
    try {
      if (await pairIfNeeded()) connected();
      else if (guestPage) showConnect();
      else showBanner(t("phone.noToken"));
    } catch (error) {
      showBanner(t("phone.failed", { message: error.message }));
    }
  })();
})();
