package main

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/azure"
)

func TestOfferedVoices(t *testing.T) {
	all := []azure.Voice{
		{Name: "en-US-EmmaMultilingualNeural", DisplayName: "Emma Multilingual", Gender: "Female", Status: "GA", Locales: []string{"en-US", "hu-HU"}},
		{Name: "en-US-AvaMultilingualNeural", DisplayName: "Ava Multilingual", Gender: "Female", Status: "GA", Locales: []string{"en-US", "de-DE"}},
		{Name: "en-US-NewMultilingualNeural", DisplayName: "New Multilingual", Gender: "Female", Status: "Preview", Locales: []string{"en-US", "hu-HU"}},
		{Name: "en-US-Ava:DragonHDLatestNeural", DisplayName: "Ava Dragon HD Latest", Gender: "Female", Status: "GA", Locales: []string{"en-US", "hu-HU"}},
		{Name: "hu-HU-TamasNeural", DisplayName: "Tamas", Gender: "Male", Status: "GA", Locales: []string{"hu-HU"}},
		{Name: "hu-HU-NoemiNeural", Status: "GA", Locales: []string{"hu-HU"}},
	}
	var got []string
	for _, v := range offeredVoices(all, "hu-HU-NoemiNeural", "hu-HU") {
		got = append(got, fmt.Sprintf("%s = %s hidden=%t", v.Name, v.Description, v.Hidden))
	}
	want := []string{
		"en-US-EmmaMultilingualNeural = Emma Multilingual (en-US, female) hidden=false",
		"hu-HU-NoemiNeural = hu-HU-NoemiNeural (hu-HU) hidden=true",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
