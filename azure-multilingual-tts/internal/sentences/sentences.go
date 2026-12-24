// Package sentences splits streamed reply text into speakable sentences.
//
// Each sentence becomes one synthesis request, so a long LLM reply starts
// speaking after its first sentence instead of after its last token. The rules
// are tuned for Hungarian, where a period also marks ordinals and dates.
//
// Replies may carry inline <lang> markup. Tags are never split, punctuation
// inside them is ignored, and a language section that spans a sentence break
// is reopened at the start of the next sentence.
package sentences

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/skateman/hh-hassio-repo/azure-multilingual-tts/internal/ssml"
)

// Words that end in a period without ending a sentence. Compared lowercased.
var abbreviations = map[string]bool{
	"kb": true, "pl": true, "stb": true, "ill": true, "dr": true, "id": true,
	"ifj": true, "özv": true, "u": true, "ún": true, "vö": true, "ford": true,
	"prof": true, "mr": true, "mrs": true, "st": true, "sz": true, "db": true,
	"kft": true, "zrt": true, "bt": true, "nyrt": true, "kht": true, "kir": true,
	"min": true, "max": true, "ca": true,
}

const (
	terminators = ".!?…"
	closers     = "\"'”’»)]"
	openers     = "„\"'«(["
)

var (
	langOpenRE  = regexp.MustCompile(`^<lang(?:\s[^<>]*)?>$`)
	langCloseRE = regexp.MustCompile(`^</\s*lang\s*>$`)
)

type Splitter struct {
	buf string
	// open holds the <lang> tags still open where the last sentence ended.
	open []string
}

// Add appends streamed text and returns the sentences it completed. A sentence
// is only released once the character after its punctuation has arrived,
// because that character decides whether the period ended the sentence.
func (s *Splitter) Add(text string) []string {
	s.buf += text
	var out []string
	for {
		end, ok := boundary(s.buf)
		if !ok {
			return out
		}
		if sentence := s.release(s.buf[:end]); sentence != "" {
			out = append(out, sentence)
		}
		s.buf = s.buf[end:]
	}
}

// Finish returns whatever text is left once the stream ends.
func (s *Splitter) Finish() string {
	rest := s.release(s.buf)
	s.buf = ""
	s.open = nil
	return rest
}

// release prefixes a sentence with the language sections still open from the
// previous one, and remembers which remain open after it.
func (s *Splitter) release(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	sentence := strings.Join(s.open, "") + raw
	for _, tag := range ssml.TagRE.FindAllString(raw, -1) {
		switch {
		case langCloseRE.MatchString(tag):
			if len(s.open) > 0 {
				s.open = s.open[:len(s.open)-1]
			}
		case langOpenRE.MatchString(tag) && !strings.HasSuffix(tag, "/>"):
			s.open = append(s.open, tag)
		}
	}
	if strings.TrimSpace(ssml.TagRE.ReplaceAllString(sentence, "")) == "" {
		return ""
	}
	return sentence
}

// tagAt reports whether a tag starts at text[i]. A tag cut off by the end of
// the buffer is reported as partial, so the caller waits for the rest.
func tagAt(text string, i int) (end int, ok, partial bool) {
	if i+1 >= len(text) || text[i] != '<' {
		return 0, false, i < len(text) && text[i] == '<' && i+1 == len(text)
	}
	next := text[i+1]
	if next != '/' && !isASCIILetter(next) {
		return 0, false, false
	}
	if next == '/' && (i+2 >= len(text) || !isASCIILetter(text[i+2])) {
		return 0, false, i+2 >= len(text)
	}
	for j := i + 1; j < len(text); j++ {
		switch text[j] {
		case '>':
			return j + 1, true, false
		case '<':
			return 0, false, false
		}
	}
	return 0, false, true
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// boundary returns where the sentence after the first complete one starts.
func boundary(text string) (int, bool) {
	i := 0
	for i < len(text) {
		if end, ok, partial := tagAt(text, i); ok {
			i = end
			continue
		} else if partial {
			return 0, false
		}

		r, size := utf8.DecodeRuneInString(text[i:])
		if r == '\n' {
			if strings.TrimSpace(ssml.TagRE.ReplaceAllString(text[:i], "")) != "" {
				return i + 1, true
			}
			i += size
			continue
		}
		if !strings.ContainsRune(terminators, r) {
			i += size
			continue
		}

		// Trailing punctuation, quotes and closing tags belong to this sentence.
		j := i + size
		for j < len(text) {
			if end, ok, partial := tagAt(text, j); ok && text[j+1] == '/' {
				j = end
				continue
			} else if partial {
				return 0, false
			}
			next, n := utf8.DecodeRuneInString(text[j:])
			if !strings.ContainsRune(terminators+closers, next) {
				break
			}
			j += n
		}
		k := skipSpace(text, j)
		if k == j {
			// Not followed by whitespace (yet): "3.5", "s.r.o." or a chunk edge.
			i += size
			continue
		}

		// Opening tags before the next word are skipped to see its first letter.
		peek := k
		for {
			if end, ok, partial := tagAt(text, peek); ok {
				peek = skipSpace(text, end)
				continue
			} else if partial {
				return 0, false
			}
			break
		}
		if peek == len(text) {
			return 0, false
		}
		next, _ := utf8.DecodeRuneInString(text[peek:])
		if r == '.' && !periodEnds(ssml.TagRE.ReplaceAllString(text[:i], ""), next) {
			i += size
			continue
		}
		return k, true
	}
	return 0, false
}

func skipSpace(text string, i int) int {
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += size
	}
	return i
}

func periodEnds(before string, next rune) bool {
	if !unicode.IsUpper(next) && !strings.ContainsRune(openers, next) {
		// Hungarian starts a sentence with a capital, so "2026. augusztus" and
		// "kb. öt" carry on.
		return false
	}
	word := before[strings.LastIndexFunc(before, unicode.IsSpace)+1:]
	word = strings.TrimLeft(word, openers)
	if word == "" {
		return true
	}
	if strings.IndexFunc(word, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
		// An ordinal: "a 2. Világháború", "4. Kerület".
		return false
	}
	if utf8.RuneCountInString(word) == 1 {
		// An initial: "J. Kovács".
		return false
	}
	return !abbreviations[strings.ToLower(word)]
}
