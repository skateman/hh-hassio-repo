package ssml

import (
	"reflect"
	"strings"
	"testing"
)

var emma = Voice{Name: "en-US-EmmaMultilingualNeural", Content: "hu-HU"}

// anyLanguage accepts every inline language, as before Azure reported the
// voice's locales.
func anyLanguage(lang string) (string, bool) {
	if strings.EqualFold(lang, "hu-HU") {
		return "", true
	}
	return lang, true
}

func onlySlovak(lang string) (string, bool) {
	switch strings.ToLower(lang) {
	case "hu-hu":
		return "", true
	case "sk-sk":
		return "sk-SK", true
	}
	return "", false
}

func TestParse(t *testing.T) {
	for name, tc := range map[string]struct {
		in      string
		resolve Resolver
		want    []Segment
	}{
		"plain": {"Szia!", anyLanguage, []Segment{{"", "Szia!"}}},
		"switch": {
			`Felhívtam <lang xml:lang="sk-SK">Novák</lang> urat.`, anyLanguage,
			[]Segment{{"", "Felhívtam "}, {"sk-SK", "Novák"}, {"", " urat."}},
		},
		"nested is flattened": {
			`<lang xml:lang="hu-HU">A <lang xml:lang="sk-SK">Michalovce</lang> állomás</lang>`, anyLanguage,
			[]Segment{{"", "A "}, {"sk-SK", "Michalovce"}, {"", " állomás"}},
		},
		"case and single quotes": {
			`a <lang xml:lang='sk-sk'>Trenčín</lang>`, onlySlovak,
			[]Segment{{"", "a "}, {"sk-SK", "Trenčín"}},
		},
		"unsupported language keeps surrounding": {
			`a <lang xml:lang="de-DE">Bundeswehr</lang> is`, onlySlovak,
			[]Segment{{"", "a Bundeswehr is"}},
		},
		"malformed locale": {
			`a <lang xml:lang="slovak">Trenčín</lang>`, anyLanguage,
			[]Segment{{"", "a Trenčín"}},
		},
		"other tags are dropped": {
			`<speak><voice name="x">Kész</voice><break time="1s"/>!</speak>`, anyLanguage,
			[]Segment{{"", "Kész!"}},
		},
		"unclosed switch runs to the end": {
			`a <lang xml:lang="sk-SK">Ján Novák`, anyLanguage,
			[]Segment{{"", "a "}, {"sk-SK", "Ján Novák"}},
		},
		"stray close is ignored": {"Kész</lang>.", anyLanguage, []Segment{{"", "Kész."}}},
		"truncated tag at the end": {
			`Kész. <lang xml:la`, anyLanguage, []Segment{{"", "Kész. "}},
		},
		"comparison is text": {"a < b & c > d", anyLanguage, []Segment{{"", "a < b & c > d"}}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Parse(tc.in, tc.resolve); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestBuildSiblings(t *testing.T) {
	segs := Parse(`Felhívtam <lang xml:lang="sk-SK">Novák</lang> urat & <társát>.`, anyLanguage)
	doc, err := Build(segs, emma, "+10%")
	if err != nil {
		t.Fatal(err)
	}
	want := `<voice name="en-US-EmmaMultilingualNeural"><prosody rate="+10.00%">` +
		`<lang xml:lang="hu-HU">Felhívtam </lang><lang xml:lang="sk-SK">Novák</lang>` +
		`<lang xml:lang="hu-HU"> urat &amp; .</lang></prosody></voice></speak>`
	if !strings.HasSuffix(doc, want) || !strings.Contains(doc, `<speak version="1.0"`) {
		t.Fatalf("got %s", doc)
	}
}

func TestBuildOwnLanguageVoiceIsNotWrapped(t *testing.T) {
	noemi := Voice{Name: "hu-HU-NoemiNeural", Content: "hu-HU"}
	doc, err := Build([]Segment{{Text: "Szia"}}, noemi, "0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(doc, "<lang") || strings.Contains(doc, "<prosody") || !strings.HasSuffix(doc, `<voice name="hu-HU-NoemiNeural">Szia</voice></speak>`) {
		t.Fatalf("got %s", doc)
	}
}

func TestNormaliseRate(t *testing.T) {
	for in, want := range map[string]string{
		"+10%": "+10.00%", "10": "+10.00%", "-5%": "-5.00%", "1.1": "1.10",
		"fast": "fast", "0": "", "": "", "bogus": "",
	} {
		if got := NormaliseRate(in); got != want {
			t.Errorf("NormaliseRate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClean(t *testing.T) {
	if got := Clean("  Első sor\n\nmásodik\x07 sor\t "); got != "Első sor második sor" {
		t.Fatalf("got %q", got)
	}
}
