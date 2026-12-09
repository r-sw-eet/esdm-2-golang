package feel

import "unicode"

// Kind is the class of a token.
type Kind int

const (
	KindNum Kind = iota
	KindStr
	KindName
	KindPunc
	KindOp
	KindEOF
)

func (k Kind) String() string {
	return [...]string{"num", "str", "name", "punc", "op", "eof"}[k]
}

// Token is one lexeme; Value is its source text, quotes included for a string.
type Token struct {
	Kind  Kind
	Value string
}

func isDigit(c rune) bool { return c >= '0' && c <= '9' }

func isAlpha(c rune) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// Tokenize splits the FEEL subset into tokens, trying the classes in the siblings' order.
func Tokenize(source string) ([]Token, error) {
	chars := []rune(source)
	n := len(chars)
	var tokens []Token
	i := 0
	for i < n {
		c := chars[i]
		start := i
		if unicode.IsSpace(c) {
			for i < n && unicode.IsSpace(chars[i]) {
				i++
			}
			continue
		}
		var kind Kind
		switch {
		case isDigit(c):
			for i < n && isDigit(chars[i]) {
				i++
			}
			if i+1 < n && chars[i] == '.' && isDigit(chars[i+1]) {
				i++
				for i < n && isDigit(chars[i]) {
					i++
				}
			}
			kind = KindNum
		case c == '"' && closes(chars[i+1:]):
			i++
			for chars[i] != '"' {
				i++
			}
			i++
			kind = KindStr
		case c == '.' && i+1 < n && chars[i+1] == '.':
			i += 2
			kind = KindPunc
		case (c == '<' || c == '>' || c == '!') && i+1 < n && chars[i+1] == '=':
			i += 2
			kind = KindOp
		case c == '=' || c == '<' || c == '>' || c == '-' || c == '+' || c == '*' || c == '/':
			i++
			kind = KindOp
		case c == '.' || c == '(' || c == ')' || c == '[' || c == ']' || c == ',' || c == '{' || c == '}' || c == ':':
			i++
			kind = KindPunc
		case isAlpha(c) || c == '_':
			for i < n && (isAlpha(chars[i]) || isDigit(chars[i]) || chars[i] == '_') {
				i++
			}
			kind = KindName
		default:
			return nil, syntaxError("Unexpected character at %d: %q", start, string(c))
		}
		tokens = append(tokens, Token{Kind: kind, Value: string(chars[start:i])})
	}
	return append(tokens, Token{Kind: KindEOF}), nil
}

func closes(rest []rune) bool {
	for _, c := range rest {
		if c == '"' {
			return true
		}
	}
	return false
}
