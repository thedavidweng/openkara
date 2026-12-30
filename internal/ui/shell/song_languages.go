package shell

import (
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songlang"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	textlanguage "golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

func songLanguageName(store *appstate.Store, code string) string {
	switch code {
	case "zh":
		return tr(store, "library.language_mandarin")
	case "yue":
		return tr(store, "library.language_cantonese")
	}
	if namer := display.Languages(textlanguage.Make(store.Locale.Get())); namer != nil {
		if name := namer.Name(textlanguage.Make(code)); name != "" {
			return name
		}
	}
	return code
}

func songLanguageNames(store *appstate.Store, codes []string) string {
	names := make([]string, len(codes))
	for i, code := range codes {
		names[i] = songLanguageName(store, code)
	}
	return strings.Join(names, ", ")
}

// languageItems adds a check item for each language. on tells which are
// checked, and toggle gets the language that the user picked. last tells which
// cannot be removed, because a song without a choice returns to automatic.
func languageItems(store *appstate.Store, m *ui.Menu, extra []string, automatic bool, on, last func(string) bool, reset func(), toggle func(string)) {
	m.Item(tr(store, "library.languageAuto")).Checked(automatic).OnClick(reset)
	m.Separator()
	codes := slices.Clone(songlang.Common)
	for _, code := range extra {
		if !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	for _, code := range codes {
		m.Item(songLanguageName(store, code)).Checked(on(code)).Disabled(last(code)).OnClick(func() { toggle(code) })
	}
}

func toggled(codes []string, code string, on bool) []string {
	codes = slices.DeleteFunc(slices.Clone(codes), func(c string) bool { return c == code })
	if on {
		codes = append(codes, code)
	}
	return codes
}

func setSongsLanguages(store *appstate.Store, songs []model.Song, languages func(model.Song) []string) {
	chosen, ids := map[string][]string{}, make([]string, len(songs))
	for i, song := range songs {
		ids[i], chosen[song.Hash] = song.Hash, languages(song)
	}
	runLibrarySongOperation(store, tr(store, "library.language"), ids, func(ctx context.Context, id string) error {
		return store.Services.Library.SetSongLanguages(ctx, id, chosen[id])
	})
}

func lyricsLanguageMenu(store *appstate.Store, m *ui.Menu, songs []model.Song) {
	m.Submenu(tr(store, "library.language"), func(sub *ui.Menu) {
		var used []string
		for _, song := range songs {
			used = append(used, song.Languages...)
		}
		all := func(code string) bool {
			return len(songs) > 0 && !slices.ContainsFunc(songs, func(song model.Song) bool { return !slices.Contains(song.Languages, code) })
		}
		automatic := !slices.ContainsFunc(songs, func(song model.Song) bool { return song.LanguagesChosen })
		last := func(code string) bool {
			return all(code) && slices.ContainsFunc(songs, func(song model.Song) bool { return len(song.Languages) == 1 })
		}
		languageItems(store, sub, used, automatic, all, last, func() {
			setSongsLanguages(store, songs, func(model.Song) []string { return nil })
		}, func(code string) {
			add := !all(code)
			setSongsLanguages(store, songs, func(song model.Song) []string { return toggled(song.Languages, code, add) })
		})
	})
}

// languagesField edits the user's choice. Without one it shows what OpenKara
// found, and the first change starts from that.
func languagesField(store *appstate.Store, chosen *ui.Signal[[]string], song *model.Song) {
	var found []string
	if song != nil && !song.LanguagesChosen {
		found = song.Languages
	}
	current := func() []string {
		if codes := chosen.Get(); len(codes) > 0 {
			return codes
		}
		return found
	}
	label := tr(store, "library.language")
	ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
		ui.Text(label).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
		ui.Button(func() string {
			if codes := current(); len(codes) > 0 {
				return songLanguageNames(store, codes)
			}
			return tr(store, "library.languageAuto")
		}).PopoverMenuButton(func(m *ui.Menu) {
			codes := current()
			languageItems(store, m, codes, len(chosen.Peek()) == 0, func(code string) bool { return slices.Contains(codes, code) },
				func(code string) bool { return len(codes) == 1 && codes[0] == code },
				func() { chosen.Set(nil) },
				func(code string) { chosen.Set(toggled(codes, code, !slices.Contains(codes, code))) })
		}).Label(func() string { return label + ": " + songLanguageNames(store, current()) })
	})
}
