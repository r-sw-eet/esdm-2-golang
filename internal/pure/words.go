package pure

import (
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

func isLetterOrDigit(c rune) bool {
	return unicode.In(c, unicode.Lu, unicode.Ll, unicode.Lt, unicode.Lm, unicode.Lo, unicode.Nd)
}

func isASCII(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			return false
		}
	}
	return true
}

// pieces are steps 1 to 4 of the sort copy; umlauts false keeps `ä` for the mark removal (a second spelling).
func pieces(text string, umlauts bool) []string {
	if isASCII(text) {
		return strings.FieldsFunc(strings.ToLower(text), func(c rune) bool {
			return !('a' <= c && c <= 'z' || '0' <= c && c <= '9')
		})
	}
	var folded strings.Builder
	for _, c := range strings.ToLower(norm.NFC.String(text)) {
		switch {
		case c == 'ä' && umlauts:
			folded.WriteString("ae")
		case c == 'ö' && umlauts:
			folded.WriteString("oe")
		case c == 'ü' && umlauts:
			folded.WriteString("ue")
		case c == 'ß':
			folded.WriteString("ss")
		default:
			folded.WriteRune(c)
		}
	}
	bare := strings.Map(func(c rune) rune {
		if unicode.Is(unicode.Mn, c) {
			return -1
		}
		return c
	}, norm.NFD.String(folded.String()))
	return strings.FieldsFunc(bare, func(c rune) bool { return !isLetterOrDigit(c) })
}

// Words are the words of a text: lower case, `ä` as `ae`, `ß` as `ss`, accents off, cut at everything that is not a
// letter or a decimal digit.
func Words(text string) []string {
	return pieces(text, true)
}

// WordsWithSecond is each word with its second spelling (`ü` as `u`), when the word had `ä`, `ö` or `ü`.
func WordsWithSecond(text string) [][2]string {
	first, second := pieces(text, true), pieces(text, false)
	out := make([][2]string, len(first))
	for i, word := range first {
		out[i][0] = word
		if len(first) == len(second) && second[i] != word {
			out[i][1] = second[i]
		}
	}
	return out
}

// SortCopy is the sort copy: the words, each digit run without leading zeros and with its length in front as two
// digits, joined by one space.
func SortCopy(text string) string {
	words := Words(text)
	for i, word := range words {
		words[i] = encodeDigits(word)
	}
	return strings.Join(words, " ")
}

func encodeDigits(word string) string {
	var out strings.Builder
	var run []rune
	flush := func() {
		if len(run) == 0 {
			return
		}
		trimmed := []rune(strings.TrimLeft(string(run), "0"))
		if len(trimmed) == 0 {
			trimmed = []rune{'0'}
		}
		for len(trimmed) > 0 {
			chunk := trimmed[:min(99, len(trimmed))]
			trimmed = trimmed[len(chunk):]
			if len(chunk) < 10 {
				out.WriteByte('0')
			}
			out.WriteString(strconv.Itoa(len(chunk)))
			out.WriteString(string(chunk))
		}
		run = run[:0]
	}
	for _, c := range word {
		if unicode.Is(unicode.Nd, c) {
			run = append(run, c)
		} else {
			flush()
			out.WriteRune(c)
		}
	}
	flush()
	return out.String()
}
