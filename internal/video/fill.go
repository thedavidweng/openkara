package video

// PagePointerMessage is what FillPageScript logs to the page's console.
const PagePointerMessage = "openkara:pointer"

// FillPageScript runs at the start of each watch page the audience display
// loads: the player fills the page, without YouTube's own control bar, which
// the display's controls replace. The page's dialogs and the player's ads and
// their skip button stay. It logs PagePointerMessage as the pointer moves over
// the page, which on Linux the window around the page never hears of.
const FillPageScript = `(() => {
  const sheet = new CSSStyleSheet();
  sheet.replaceSync(` + "`" + `
    html, body, ytd-app { overflow: hidden !important; background: #000 !important; }
    ytd-masthead, #masthead-container, ytd-mini-guide-renderer, ytd-watch-flexy #below, ytd-watch-flexy #secondary { display: none !important; }
    #movie_player { position: fixed !important; inset: 0 !important; width: 100vw !important; height: 100vh !important; z-index: 2000 !important; border-radius: 0 !important; background: #000 !important; }
    #movie_player .html5-video-container { width: 100% !important; height: 100% !important; }
    #movie_player video { inset: 0 !important; width: 100% !important; height: 100% !important; object-fit: contain !important; }
    #movie_player :is(.ytp-chrome-top, .ytp-chrome-bottom, .ytp-gradient-top, .ytp-gradient-bottom) { display: none !important; }
  ` + "`" + `);
  document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];
  let told = 0;
  for (const type of ['pointermove', 'pointerdown']) {
    addEventListener(type, () => {
      if (Date.now() - told < 500) { return; }
      told = Date.now();
      console.debug('` + PagePointerMessage + `');
    }, { capture: true, passive: true });
  }
})();`
