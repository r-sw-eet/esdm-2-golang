package feel

import (
	"slices"
	"strconv"
)

var oneWordFunctions = []string{"date", "duration", "contains", "count", "sum"}

func rangeOf(value, low, high Node) Node {
	return &And{L: bin(OpGe, value, low), R: bin(OpLe, value, high)}
}

// Parse reads one expression of the 0002 subset by recursive descent.
// Precedence, loosest first: if and quantifier, or, and, comparison, additive, multiplicative, path.
func Parse(source string) (Node, error) {
	tokens, err := Tokenize(source)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	ast, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if err := p.expectKind(KindEOF); err != nil {
		return nil, err
	}
	return ast, nil
}

type parser struct {
	tokens []Token
	i      int
}

func (p *parser) peek() Token { return p.tokens[p.i] }

func (p *parser) valueAt(offset int) (string, bool) {
	if p.i+offset < len(p.tokens) {
		return p.tokens[p.i+offset].Value, true
	}
	return "", false
}

func (p *parser) advance() { p.i++ }

func (p *parser) at(value string) bool { return p.peek().Value == value }

func (p *parser) isKeyword(keyword string) bool {
	t := p.peek()
	return t.Kind == KindName && t.Value == keyword
}

func (p *parser) eat(value string) error {
	if !p.at(value) {
		return syntaxError("Expected %q, got %q", value, p.peek().Value)
	}
	p.advance()
	return nil
}

func (p *parser) expectKind(kind Kind) error {
	if p.peek().Kind != kind {
		return syntaxError("Expected %s, got %q", kind, p.peek().Value)
	}
	return nil
}

func (p *parser) keyword(keyword, message string) error {
	if !p.isKeyword(keyword) {
		return syntaxError("%s", message)
	}
	p.advance()
	return nil
}

func (p *parser) parseOr() (Node, error) {
	if p.isKeyword("every") || p.isKeyword("some") {
		every := p.isKeyword("every")
		p.advance()
		variable := p.peek().Value
		if err := p.expectKind(KindName); err != nil {
			return nil, err
		}
		p.advance()
		if err := p.keyword("in", `Expected "in" in a quantified expression`); err != nil {
			return nil, err
		}
		collection, err := p.parsePostfix()
		if err != nil {
			return nil, err
		}
		if err := p.keyword("satisfies", `Expected "satisfies" in a quantified expression`); err != nil {
			return nil, err
		}
		predicate, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		return &Quant{Every: every, Variable: variable, Collection: collection, Predicate: predicate}, nil
	}

	if p.isKeyword("if") {
		p.advance()
		c, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if err := p.keyword("then", `Expected "then" in a conditional`); err != nil {
			return nil, err
		}
		a, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if err := p.keyword("else", `Expected "else" in a conditional`); err != nil {
			return nil, err
		}
		b, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		return &Cond{C: c, A: a, B: b}, nil
	}

	left, err := p.parseAnd()
	for err == nil && p.isKeyword("or") {
		p.advance()
		var right Node
		right, err = p.parseAnd()
		left = &Or{L: left, R: right}
	}
	return left, err
}

func (p *parser) parseAnd() (Node, error) {
	left, err := p.parseComparison()
	for err == nil && p.isKeyword("and") {
		p.advance()
		var right Node
		right, err = p.parseComparison()
		left = &And{L: left, R: right}
	}
	return left, err
}

func (p *parser) parseComparison() (Node, error) {
	left, err := p.parseAdditive()
	if err != nil {
		return nil, err
	}
	t := p.peek()
	if op, ok := ParseOp(t.Value); ok && t.Kind == KindOp && op.IsComparison() {
		p.advance()
		right, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		return bin(op, left, right), nil
	}
	if p.isKeyword("in") {
		p.advance()
		return p.parseMembership(left)
	}
	if p.isKeyword("between") {
		p.advance()
		low, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		if err := p.keyword("and", `Expected "and" in a between expression`); err != nil {
			return nil, err
		}
		high, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		return rangeOf(left, low, high), nil
	}
	return left, nil
}

func (p *parser) parseAdditive() (Node, error) {
	left, err := p.parseMultiplicative()
	for err == nil && (p.at("+") || p.at("-")) {
		op := OpSub
		if p.at("+") {
			op = OpAdd
		}
		p.advance()
		var right Node
		right, err = p.parseMultiplicative()
		left = bin(op, left, right)
	}
	return left, err
}

func (p *parser) parseMultiplicative() (Node, error) {
	left, err := p.parsePostfix()
	for err == nil && (p.at("*") || p.at("/")) {
		op := OpDiv
		if p.at("*") {
			op = OpMul
		}
		p.advance()
		var right Node
		right, err = p.parsePostfix()
		left = bin(op, left, right)
	}
	return left, err
}

func (p *parser) parsePostfix() (Node, error) {
	node, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		switch {
		case p.at("."):
			p.advance()
			property := p.peek().Value
			if err := p.expectKind(KindName); err != nil {
				return nil, err
			}
			p.advance()
			node = &Path{Target: node, Property: property}
		case p.at("["):
			p.advance()
			predicate, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			if err := p.eat("]"); err != nil {
				return nil, err
			}
			node = &Filter{List: node, Predicate: predicate}
		default:
			return node, nil
		}
	}
}

// parseContext reads `{ key: expression, ... }`; a key is a name or a string literal.
func (p *parser) parseContext() (Node, error) {
	if err := p.eat("{"); err != nil {
		return nil, err
	}
	var entries []Entry
	for !p.at("}") {
		t := p.peek()
		var key string
		switch t.Kind {
		case KindName:
			key = t.Value
		case KindStr:
			key = t.Value[1 : len(t.Value)-1]
		default:
			return nil, syntaxError("Expected a context key, got %q", t.Value)
		}
		p.advance()
		if err := p.eat(":"); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(entries, func(e Entry) bool { return e.Key == key }) {
			return nil, syntaxError("Context assigns %q twice", key)
		}
		value, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{Key: key, Value: value})
		if !p.at(",") {
			break
		}
		p.advance()
	}
	if err := p.eat("}"); err != nil {
		return nil, err
	}
	return &Context{Entries: entries}, nil
}

// twoWordFunction gives the function name if this token, plus maybe the next, starts a supported call.
func (p *parser) twoWordFunction(name string) (string, bool) {
	next, _ := p.valueAt(1)
	after, _ := p.valueAt(2)
	if (name == "starts" || name == "ends") && next == "with" && after == "(" {
		return name + " with", true
	}
	if name == "list" && next == "contains" && after == "(" {
		return "list contains", true
	}
	if slices.Contains(oneWordFunctions, name) && next == "(" {
		return name, true
	}
	return "", false
}

func (p *parser) arguments() ([]Node, error) {
	if err := p.eat("("); err != nil {
		return nil, err
	}
	args := []Node{}
	if !p.at(")") {
		for {
			arg, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			args = append(args, arg)
			if !p.at(",") {
				break
			}
			p.advance()
		}
	}
	if err := p.eat(")"); err != nil {
		return nil, err
	}
	return args, nil
}

func (p *parser) parseMembership(left Node) (Node, error) {
	if err := p.eat("["); err != nil {
		return nil, err
	}
	if p.at("]") {
		p.advance()
		return &In{E: left, List: []Node{}}, nil
	}
	first, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	if p.at("..") {
		p.advance()
		high, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		if err := p.eat("]"); err != nil {
			return nil, err
		}
		return rangeOf(left, first, high), nil
	}
	items := []Node{first}
	for p.at(",") {
		p.advance()
		item, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := p.eat("]"); err != nil {
		return nil, err
	}
	return &In{E: left, List: items}, nil
}

func (p *parser) parsePrimary() (Node, error) {
	t := p.peek()
	if p.at("-") {
		p.advance()
		if p.peek().Kind == KindNum {
			value := number(p.peek().Value)
			p.advance()
			return &Num{Value: -value}, nil
		}
		e, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		return &Neg{E: e}, nil
	}
	if p.at("(") {
		p.advance()
		e, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if err := p.eat(")"); err != nil {
			return nil, err
		}
		return e, nil
	}
	if p.at("{") && t.Kind == KindPunc {
		return p.parseContext()
	}
	if p.isKeyword("not") {
		p.advance()
		if err := p.eat("("); err != nil {
			return nil, err
		}
		e, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if err := p.eat(")"); err != nil {
			return nil, err
		}
		return &Not{E: e}, nil
	}
	switch t.Kind {
	case KindNum:
		p.advance()
		return &Num{Value: number(t.Value)}, nil
	case KindStr:
		p.advance()
		return &Str{Value: t.Value[1 : len(t.Value)-1]}, nil
	case KindName:
		return p.parseName(t.Value)
	}
	return nil, syntaxError("Unexpected token %q", t.Value)
}

func (p *parser) parseName(name string) (Node, error) {
	switch name {
	case "null":
		p.advance()
		return &Null{}, nil
	case "true", "false":
		p.advance()
		return &Bool{Value: name == "true"}, nil
	}
	if fn, ok := p.twoWordFunction(name); ok {
		p.advance()
		if fn != name {
			p.advance()
		}
		args, err := p.arguments()
		if err != nil {
			return nil, err
		}
		return &Call{Func: fn, Args: args}, nil
	}
	if name == "today" || name == "now" {
		p.advance()
		if err := p.eat("("); err != nil {
			return nil, err
		}
		if err := p.eat(")"); err != nil {
			return nil, err
		}
		return &Call{Func: name, Args: []Node{}}, nil
	}
	p.advance()
	return &Id{Name: name}, nil
}

func number(text string) float64 {
	// The lexer yields only `\d+(\.\d+)?`, which always parses.
	v, _ := strconv.ParseFloat(text, 64)
	return v
}
