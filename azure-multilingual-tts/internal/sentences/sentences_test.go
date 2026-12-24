package sentences

import (
	"reflect"
	"testing"
)

func split(chunks ...string) []string {
	var s Splitter
	var out []string
	for _, c := range chunks {
		out = append(out, s.Add(c)...)
	}
	if rest := s.Finish(); rest != "" {
		out = append(out, rest)
	}
	return out
}

func TestSplitter(t *testing.T) {
	for name, tc := range map[string]struct {
		chunks []string
		want   []string
	}{
		"sentences": {
			[]string{"Felkapcsoltam a lámpát. Kint 21 fok van! Kell még valami?"},
			[]string{"Felkapcsoltam a lámpát.", "Kint 21 fok van!", "Kell még valami?"},
		},
		"date ordinal": {
			[]string{"Ma 2026. augusztus 4. van. Szép napot!"},
			[]string{"Ma 2026. augusztus 4. van.", "Szép napot!"},
		},
		"ordinal before capital": {
			[]string{"A 2. Világháború után."},
			[]string{"A 2. Világháború után."},
		},
		"abbreviation and initial": {
			[]string{"Dr. Kovács J. Péter kb. öt percet kér. Rendben."},
			[]string{"Dr. Kovács J. Péter kb. öt percet kér.", "Rendben."},
		},
		"decimal": {
			[]string{"A hőmérséklet 21.5 fok. Jó."},
			[]string{"A hőmérséklet 21.5 fok.", "Jó."},
		},
		"quoted": {
			[]string{"Azt mondta: „Kész.” Utána elment."},
			[]string{"Azt mondta: „Kész.”", "Utána elment."},
		},
		"streamed token by token": {
			[]string{"Rend", "ben", ".", " ", "A konyhá", "ban ", "18 fok", " van."},
			[]string{"Rendben.", "A konyhában 18 fok van."},
		},
		"tag split across chunks": {
			[]string{`Felhívtam <lang xml:la`, `ng="sk-SK">Novák`, `</lang> urat. Hol`, `nap jön.`},
			[]string{`Felhívtam <lang xml:lang="sk-SK">Novák</lang> urat.`, "Holnap jön."},
		},
		"period inside a section, closed after it": {
			[]string{`Ott van a <lang xml:lang="sk-SK">Novák s.r.o.</lang> Holnap.`},
			[]string{`Ott van a <lang xml:lang="sk-SK">Novák s.r.o.</lang>`, "Holnap."},
		},
		"capital hidden behind an opening tag": {
			[]string{`Kész. <lang xml:lang="sk-SK">Novák</lang> jön.`},
			[]string{"Kész.", `<lang xml:lang="sk-SK">Novák</lang> jön.`},
		},
		"lowercase behind an opening tag carries on": {
			[]string{`Ma 4. <lang xml:lang="sk-SK">ďalší</lang> nap.`},
			[]string{`Ma 4. <lang xml:lang="sk-SK">ďalší</lang> nap.`},
		},
		"section spanning a sentence break is reopened": {
			[]string{`<lang xml:lang="sk-SK">Dobrý deň. Ako sa máte?</lang> Jól.`},
			[]string{`<lang xml:lang="sk-SK">Dobrý deň.`, `<lang xml:lang="sk-SK">Ako sa máte?</lang>`, "Jól."},
		},
		"comparison is not a tag": {
			[]string{"Ha a < b, kész. Igen."},
			[]string{"Ha a < b, kész.", "Igen."},
		},
		"list lines": {
			[]string{"Nyitva:\n- konyhaablak\n- bejárati ajtó"},
			[]string{"Nyitva:", "- konyhaablak", "- bejárati ajtó"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := split(tc.chunks...); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestSplitterWaitsForNextCharacter(t *testing.T) {
	var s Splitter
	if got := s.Add("Ma augusztus 4. "); len(got) != 0 {
		t.Fatalf("released %q before seeing the next word", got)
	}
	if got := s.Add("van."); len(got) != 0 {
		t.Fatalf("lowercase continuation was split: %q", got)
	}
}

func TestSplitterWaitsForTagEnd(t *testing.T) {
	var s Splitter
	if got := s.Add(`Kész. <lang xml:lang="sk`); len(got) != 0 {
		t.Fatalf("released %q before the tag ended", got)
	}
	if got := s.Add(`-SK">Novák</lang> jön.`); !reflect.DeepEqual(got, []string{"Kész."}) {
		t.Fatalf("got %q", got)
	}
}
