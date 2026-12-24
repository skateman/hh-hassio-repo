package ssml

import (
	"regexp"
	"strings"
)

// Segment is a stretch of reply text in one language. An empty Lang means the
// reply's own language.
type Segment struct {
	Lang string
	Text string
}

var (
	// TagRE matches anything shaped like a markup tag. The sentence splitter uses
	// the same shape, so both agree on what is markup and what is text.
	TagRE      = regexp.MustCompile(`</?[A-Za-z][^<>]*>`)
	partialRE  = regexp.MustCompile(`</?[A-Za-z][^<>]*$`)
	langOpenRE = regexp.MustCompile(`^<lang(?:\s[^<>]*)?>$`)
	langAttrRE = regexp.MustCompile(`(?:xml:)?lang\s*=\s*["']([^"']*)["']`)
	localeRE   = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,4})+$`)
)

// Resolver maps a language requested by an inline tag to the locale to speak
// it in. It returns ok=false when the voice cannot speak it, and "" for the
// reply's own language.
type Resolver func(lang string) (locale string, ok bool)

// Parse splits text, typically LLM output, into language segments.
//
// Only <lang xml:lang="xx-YY"> switches language. Nested switches are
// flattened, because Azure silently ignores a <lang> inside another one. Any
// other tag is dropped unspoken, so a reply cannot inject arbitrary SSML, and
// a tag the voice cannot honour keeps its text in the surrounding language.
func Parse(text string, resolve Resolver) []Segment {
	text = partialRE.ReplaceAllString(text, "")

	var segs []Segment
	var stack []string
	current := func() string {
		if len(stack) == 0 {
			return ""
		}
		return stack[len(stack)-1]
	}
	add := func(s string) {
		if s == "" {
			return
		}
		lang := current()
		if n := len(segs); n > 0 && segs[n-1].Lang == lang {
			segs[n-1].Text += s
			return
		}
		segs = append(segs, Segment{Lang: lang, Text: s})
	}

	last := 0
	for _, loc := range TagRE.FindAllStringIndex(text, -1) {
		add(text[last:loc[0]])
		last = loc[1]

		tag := text[loc[0]:loc[1]]
		switch {
		case strings.EqualFold(strings.Join(strings.Fields(tag), ""), "</lang>"):
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case langOpenRE.MatchString(tag) && !strings.HasSuffix(tag, "/>"):
			lang := current()
			if m := langAttrRE.FindStringSubmatch(tag); m != nil && localeRE.MatchString(m[1]) {
				if locale, ok := resolve(m[1]); ok {
					lang = locale
				}
			}
			stack = append(stack, lang)
		}
	}
	add(text[last:])
	return segs
}

// Plain returns the text of segs without any language marking.
func Plain(segs []Segment) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.Text)
	}
	return b.String()
}

// Foreign reports whether any segment switches language.
func Foreign(segs []Segment) bool {
	for _, s := range segs {
		if s.Lang != "" {
			return true
		}
	}
	return false
}
