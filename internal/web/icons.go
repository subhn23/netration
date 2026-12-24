package web

import "html/template"

// Line icons on a 24×24 grid, drawn with square ends to suit Sutra.
var iconPaths = map[string]string{
	"dashboard":  `M3 3h8v10H3z M13 3h8v6h-8z M13 11h8v10h-8z M3 15h8v6H3z`,
	"users":      `M9 4a4 4 0 100 8 4 4 0 000-8z M2 21v-2a5 5 0 015-5h4a5 5 0 015 5v2 M16 4a4 4 0 010 8 M22 21v-2a5 5 0 00-4-4.9`,
	"groups":     `M12 2l10 5-10 5L2 7z M2 12l10 5 10-5 M2 17l10 5 10-5`,
	"network":    `M9 2h6v6H9z M2 16h6v6H2z M16 16h6v6h-6z M12 8v4 M5 16v-4h14v4`,
	"logs":       `M5 2h10l4 4v16H5z M14 2v5h5 M8 12h8 M8 16h8`,
	"admins":     `M12 2l8 3v7c0 5-3.5 8.5-8 10-4.500-1.500-8-5-8-10V5z M8.500 12l2.500 2.500 4.500-5`,
	"branding":   `M12 2a10 10 0 100 20c1.500 0 2-1 2-2 0-1.500-1.500-1.500-1.500-3s1-2 2.500-2h3a4 4 0 004-4C22 6 17.500 2 12 2z M7 11h.01 M9.500 7h.01 M14.500 7h.01`,
	"signout":    `M10 3H4v18h6 M15 7l5 5-5 5 M20 12H9`,
	"signin":     `M14 3h6v18h-6 M9 7l5 5-5 5 M14 12H3`,
	"phone":      `M7 2h10v20H7z M11 18h2`,
	"device":     `M7 2h10v20H7z M11 18h2`,
	"download":   `M12 3v12 M6 10l6 6 6-6 M4 21h16`,
	"upload":     `M12 17V5 M6 10l6-6 6 6 M4 21h16`,
	"today":      `M3 5h18v16H3z M3 10h18 M8 2v5 M16 2v5`,
	"chart":      `M4 3v18h17 M8 17v-5 M13 17V7 M18 17v-8`,
	"alert":      `M12 3l10 18H2z M12 10v5 M12 18h.01`,
	"plus":       `M12 4v16 M4 12h16`,
	"search":     `M11 4a7 7 0 100 14 7 7 0 000-14z M16 16l5 5`,
	"disconnect": `M6 6l12 12 M18 6L6 18`,
	"disable":    `M12 3a9 9 0 100 18 9 9 0 000-18z M5.600 5.600l12.800 12.800`,
	"check":      `M4 12l5 5L20 6`,
	"save":       `M4 4h13l3 3v13H4z M8 4v5h7V4 M8 20v-6h8v6`,
	"trash":      `M4 7h16 M9 7V4h6v3 M6 7l1 14h10l1-14`,
	"key":        `M8 11a4 4 0 100 8 4 4 0 000-8z M11 12l9-9 M17 6l3 3`,
	"speed":      `M4 18a9 9 0 1116 0 M12 15l4-5`,
	"tablet":     `M4 2h16v20H4z M11 18h2`,
	"laptop":     `M4 5h16v11H4z M2 19h20`,
	"unknown":    `M5 3h14v18H5z M9.500 9a2.500 2.500 0 115 0c0 2-2.500 2-2.500 4 M12 17h.01`,
	"globe":      `M12 3a9 9 0 100 18 9 9 0 000-18z M3 12h18 M12 3c3 3 3 15 0 18 M12 3c-3 3-3 15 0 18`,
	"nointernet": `M12 3a9 9 0 100 18 9 9 0 000-18z M3 12h18 M4 4l16 16`,
	"wifi":       `M2 9a15 15 0 0120 0 M5 13a10 10 0 0114 0 M8.500 16.500a5 5 0 017 0 M12 20h.01`,
	"offline":    `M12 3a9 9 0 100 18 9 9 0 000-18z M8 12h8`,
	"pin":        `M8 3h8 M9 3v7l-3 4h12l-3-4V3 M12 14v7`,
	"system":     `M7 7h10v10H7z M9 2v5 M15 2v5 M9 17v5 M15 17v5 M2 9h5 M2 15h5 M17 9h5 M17 15h5`,
	"hash":       `M9 3L7 21 M17 3l-2 18 M4 9h17 M3 15h17`,
	"address":    `M12 22s7-6 7-12a7 7 0 10-14 0c0 6 7 12 7 12z M12 8a2 2 0 100 4 2 2 0 000-4z`,
	"clock":      `M12 3a9 9 0 100 18 9 9 0 000-18z M12 7v5l3 3`,
	"sun":        `M12 8a4 4 0 100 8 4 4 0 000-8z M12 2v3 M12 19v3 M2 12h3 M19 12h3 M5 5l2 2 M17 17l2 2 M19 5l-2 2 M7 17l-2 2`,
	"moon":       `M20 14.500A8.500 8.500 0 019.500 4a8.500 8.500 0 1010.500 10.500z`,
	"auto":       `M12 3a9 9 0 100 18 9 9 0 000-18z M12 3v18 M12 7h6 M12 12h9 M12 17h6`,
	"settings":   `M4 6h16 M4 12h16 M4 18h16 M9 4v4 M15 10v4 M7 16v4`,
}

// icon draws a named icon. Only the fixed paths above ever reach the markup.
func icon(name, slot string) template.HTML {
	d, ok := iconPaths[name]
	if !ok {
		return ""
	}
	return template.HTML(`<svg class="icon"` + slot + ` viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" aria-hidden="true" focusable="false"><path d="` + d + `"/></svg>`)
}
