package main

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/plugins/updater"

	"github.com/thedavidweng/openkara/internal/i18n"
)

func TestUpdateWindowIsTranslatedInEveryAppLanguage(t *testing.T) {
	translator, err := i18n.New("en")
	if err != nil {
		t.Fatal(err)
	}
	english := updater.LocalizedStrings("en")
	for _, locale := range translator.SupportedLocales() {
		if locale.Code == "en" || updater.LocalizedStrings(locale.Code) != english {
			continue
		}
		texts := reflect.ValueOf(updateStrings[locale.Code])
		for i := range texts.NumField() {
			if texts.Field(i).String() == "" {
				t.Errorf("%s: %s is not translated", locale.Code, texts.Type().Field(i).Name)
			}
		}
	}
}
