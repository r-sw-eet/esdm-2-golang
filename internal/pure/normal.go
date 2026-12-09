package pure

import "golang.org/x/text/unicode/norm"

// composed is a text in Unicode normal form C.
func composed(text string) string {
	return norm.NFC.String(text)
}
