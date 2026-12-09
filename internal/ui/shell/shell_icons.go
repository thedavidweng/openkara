package shell

import "github.com/egoist/mygo/ui"

func shellSVG(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	panelLeftSVG   = shellSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M9 3v18"/>`)
	uploadCloudSVG = shellSVG(`<path d="M12 13v8"/><path d="M4 14.899A7 7 0 1 1 15.71 8h1.79a4.5 4.5 0 0 1 2.5 8.242"/><path d="m8 17 4-4 4 4"/>`)
	layersSVG      = shellSVG(`<path d="m12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83Z"/><path d="m22 17.65-9.17 4.16a2 2 0 0 1-1.66 0L2 17.65"/><path d="m22 12.65-9.17 4.16a2 2 0 0 1-1.66 0L2 12.65"/>`)
	arrowLeftSVG   = shellSVG(`<path d="m12 19-7-7 7-7"/><path d="M19 12H5"/>`)
	linkSVG        = shellSVG(`<path d="M9 17H7A5 5 0 0 1 7 7h2"/><path d="M15 7h2a5 5 0 1 1 0 10h-2"/><path d="M8 12h8"/>`)
	listMusicSVG   = shellSVG(`<path d="M21 15V6"/><path d="M18.5 18a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5Z"/><path d="M12 12H3"/><path d="M16 6H3"/><path d="M12 18H3"/>`)
	checkCircleSVG = shellSVG(`<circle cx="12" cy="12" r="10"/><path d="m9 12 2 2 4-4"/>`)
	music2SVG      = shellSVG(`<circle cx="8" cy="18" r="4"/><path d="M12 18V2l7 4"/>`)
	folderSVG      = shellSVG(`<path fill="currentColor" fill-opacity="0.2" d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>`)
	minusSVG       = shellSVG(`<path d="M5 12h14"/>`)
	squareSVG      = shellSVG(`<rect width="18" height="18" x="3" y="3" rx="2"/>`)
	closeSVG       = shellSVG(`<path d="M6 6l12 12"/><path d="M18 6 6 18"/>`)
	globeSVG       = shellSVG(`<circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/>`)
	copySVG        = shellSVG(`<rect width="14" height="14" x="8" y="8" rx="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>`)
	retrySVG       = shellSVG(`<path d="M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/>`)
)
