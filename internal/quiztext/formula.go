package quiztext

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// expr is a parsed formula, evaluated to generate the solutions New Quizzes
// stores with a formula question.
type expr interface {
	eval(env map[string]float64) (float64, error)
	walk(func(name string))
}

type num float64
type ident string
type unary struct {
	op byte
	x  expr
}
type binop struct {
	op   byte
	l, r expr
}
type call struct {
	fn   string
	args []expr
}

var constants = map[string]float64{"pi": math.Pi, "e": math.E}

var functions = map[string]func(...float64) (float64, error){
	"sqrt":  fn1(math.Sqrt),
	"abs":   fn1(math.Abs),
	"ln":    fn1(math.Log),
	"log":   fn1(math.Log10),
	"exp":   fn1(math.Exp),
	"sin":   fn1(math.Sin),
	"cos":   fn1(math.Cos),
	"tan":   fn1(math.Tan),
	"asin":  fn1(math.Asin),
	"acos":  fn1(math.Acos),
	"atan":  fn1(math.Atan),
	"floor": fn1(math.Floor),
	"ceil":  fn1(math.Ceil),
	"round": fn1(math.Round),
	"min":   fnN(func(a ...float64) float64 { return slices.Min(a) }),
	"max":   fnN(func(a ...float64) float64 { return slices.Max(a) }),
	"pow": func(a ...float64) (float64, error) {
		if len(a) != 2 {
			return 0, errors.New("pow takes two arguments")
		}
		return math.Pow(a[0], a[1]), nil
	},
}

func fn1(f func(float64) float64) func(...float64) (float64, error) {
	return func(a ...float64) (float64, error) {
		if len(a) != 1 {
			return 0, errors.New("takes one argument")
		}
		return f(a[0]), nil
	}
}

func fnN(f func(...float64) float64) func(...float64) (float64, error) {
	return func(a ...float64) (float64, error) {
		if len(a) == 0 {
			return 0, errors.New("takes at least one argument")
		}
		return f(a...), nil
	}
}

func (n num) eval(map[string]float64) (float64, error) { return float64(n), nil }
func (n num) walk(func(string))                        {}

func (v ident) eval(env map[string]float64) (float64, error) {
	if x, ok := env[string(v)]; ok {
		return x, nil
	}
	if c, ok := constants[string(v)]; ok {
		return c, nil
	}
	return 0, fmt.Errorf("unknown variable %s", v)
}

func (v ident) walk(f func(string)) {
	if _, ok := constants[string(v)]; !ok {
		f(string(v))
	}
}

func (u unary) eval(env map[string]float64) (float64, error) {
	x, err := u.x.eval(env)
	if u.op == '-' {
		x = -x
	}
	return x, err
}

func (u unary) walk(f func(string)) { u.x.walk(f) }

func (b binop) eval(env map[string]float64) (float64, error) {
	l, err := b.l.eval(env)
	if err != nil {
		return 0, err
	}
	r, err := b.r.eval(env)
	if err != nil {
		return 0, err
	}
	switch b.op {
	case '+':
		return l + r, nil
	case '-':
		return l - r, nil
	case '*':
		return l * r, nil
	case '/':
		return l / r, nil
	}
	return math.Pow(l, r), nil
}

func (b binop) walk(f func(string)) { b.l.walk(f); b.r.walk(f) }

func (c call) eval(env map[string]float64) (float64, error) {
	args := make([]float64, len(c.args))
	for i, a := range c.args {
		v, err := a.eval(env)
		if err != nil {
			return 0, err
		}
		args[i] = v
	}
	v, err := functions[c.fn](args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", c.fn, err)
	}
	return v, nil
}

func (c call) walk(f func(string)) {
	for _, a := range c.args {
		a.walk(f)
	}
}

// vars lists the variables an expression uses, in order of first use.
func vars(e expr) []string {
	var out []string
	e.walk(func(n string) {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	})
	return out
}

type parsedExpr struct{ expr }

func (p parsedExpr) vars() []string { return vars(p.expr) }

// parseExpr parses a formula by recursive descent:
//
//	sum     = product { ("+" | "-") product }
//	product = sign { ("*" | "/") sign }
//	sign    = ("+" | "-") sign | power
//	power   = primary [ "^" sign ]
//	primary = number | name [ "(" sum { "," sum } ")" ] | "(" sum ")"
func parseExpr(s string) (parsedExpr, error) {
	p := &exprParser{src: s}
	p.next()
	e, err := p.sum()
	if err != nil {
		return parsedExpr{}, err
	}
	if p.tok != "" {
		return parsedExpr{}, fmt.Errorf("unexpected %q", p.tok)
	}
	return parsedExpr{e}, nil
}

type exprParser struct {
	src string
	pos int
	tok string
}

func (p *exprParser) next() {
	for p.pos < len(p.src) && p.src[p.pos] == ' ' {
		p.pos++
	}
	if p.pos >= len(p.src) {
		p.tok = ""
		return
	}
	start := p.pos
	c := rune(p.src[p.pos])
	switch {
	case unicode.IsDigit(c) || c == '.':
		for p.pos < len(p.src) && (unicode.IsDigit(rune(p.src[p.pos])) || p.src[p.pos] == '.') {
			p.pos++
		}
		if p.pos < len(p.src) && (p.src[p.pos] == 'e' || p.src[p.pos] == 'E') {
			p.pos++
			if p.pos < len(p.src) && (p.src[p.pos] == '+' || p.src[p.pos] == '-') {
				p.pos++
			}
			for p.pos < len(p.src) && unicode.IsDigit(rune(p.src[p.pos])) {
				p.pos++
			}
		}
	case unicode.IsLetter(c) || c == '_':
		for p.pos < len(p.src) && (unicode.IsLetter(rune(p.src[p.pos])) || unicode.IsDigit(rune(p.src[p.pos])) || p.src[p.pos] == '_') {
			p.pos++
		}
	default:
		p.pos++
	}
	p.tok = p.src[start:p.pos]
}

func (p *exprParser) sum() (expr, error) {
	l, err := p.product()
	for err == nil && (p.tok == "+" || p.tok == "-") {
		op := p.tok[0]
		p.next()
		var r expr
		if r, err = p.product(); err == nil {
			l = binop{op, l, r}
		}
	}
	return l, err
}

func (p *exprParser) product() (expr, error) {
	l, err := p.sign()
	for err == nil && (p.tok == "*" || p.tok == "/") {
		op := p.tok[0]
		p.next()
		var r expr
		if r, err = p.sign(); err == nil {
			l = binop{op, l, r}
		}
	}
	return l, err
}

func (p *exprParser) sign() (expr, error) {
	if p.tok == "-" || p.tok == "+" {
		op := p.tok[0]
		p.next()
		x, err := p.sign()
		return unary{op, x}, err
	}
	return p.power()
}

func (p *exprParser) power() (expr, error) {
	base, err := p.primary()
	if err != nil || p.tok != "^" {
		return base, err
	}
	p.next()
	exp, err := p.sign()
	return binop{'^', base, exp}, err
}

func (p *exprParser) primary() (expr, error) {
	tok := p.tok
	switch {
	case tok == "":
		return nil, errors.New("unexpected end of formula")
	case tok == "(":
		p.next()
		e, err := p.sum()
		if err != nil {
			return nil, err
		}
		if p.tok != ")" {
			return nil, errors.New("missing )")
		}
		p.next()
		return e, nil
	case unicode.IsDigit(rune(tok[0])) || tok[0] == '.':
		v, err := strconv.ParseFloat(tok, 64)
		if err != nil {
			return nil, fmt.Errorf("bad number %q", tok)
		}
		p.next()
		return num(v), nil
	case unicode.IsLetter(rune(tok[0])) || tok[0] == '_':
		p.next()
		if p.tok != "(" {
			return ident(tok), nil
		}
		if _, ok := functions[tok]; !ok {
			return nil, fmt.Errorf("unknown function %s", tok)
		}
		p.next()
		var args []expr
		for {
			a, err := p.sum()
			if err != nil {
				return nil, err
			}
			args = append(args, a)
			if p.tok == ")" {
				p.next()
				return call{tok, args}, nil
			}
			if p.tok != "," {
				return nil, fmt.Errorf("expected , or ) after an argument to %s", tok)
			}
			p.next()
		}
	}
	return nil, fmt.Errorf("unexpected %q", tok)
}

// formatSolution writes a generated answer as New Quizzes does: with
// scientific notation, "9.41*10^0"; otherwise a decimal.
func formatSolution(v float64, scientific bool) string {
	if !scientific {
		return strings.TrimSuffix(strings.TrimRight(strconv.FormatFloat(v, 'f', 4, 64), "0"), ".")
	}
	if v == 0 {
		return "0.00*10^0"
	}
	exp := int(math.Floor(math.Log10(math.Abs(v))))
	mant := v / math.Pow(10, float64(exp))
	if math.Abs(mant) >= 9.995 {
		mant /= 10
		exp++
	}
	return fmt.Sprintf("%.2f*10^%d", mant, exp)
}

// Node is a parsed formula in a form other packages can translate. Op is
// "num" (Num), "var" (Name, a variable), "const" (Name, pi or e), "neg",
// one of + - * / ^ (two Args), or a function name (Args).
type Node struct {
	Op   string
	Num  float64
	Name string
	Args []Node
}

// ParseFormula parses a formula question's formula. Names in vars are
// variables even where they shadow a constant.
func ParseFormula(s string, vars []string) (Node, error) {
	p, err := parseExpr(s)
	if err != nil {
		return Node{}, err
	}
	return tree(p.expr, vars), nil
}

func tree(e expr, vars []string) Node {
	switch e := e.(type) {
	case num:
		return Node{Op: "num", Num: float64(e)}
	case ident:
		if _, ok := constants[string(e)]; ok && !slices.Contains(vars, string(e)) {
			return Node{Op: "const", Name: string(e)}
		}
		return Node{Op: "var", Name: string(e)}
	case unary:
		if e.op == '-' {
			return Node{Op: "neg", Args: []Node{tree(e.x, vars)}}
		}
		return tree(e.x, vars)
	case binop:
		return Node{Op: string(e.op), Args: []Node{tree(e.l, vars), tree(e.r, vars)}}
	case call:
		n := Node{Op: e.fn}
		for _, a := range e.args {
			n.Args = append(n.Args, tree(a, vars))
		}
		return n
	}
	panic(fmt.Sprintf("unknown formula node %T", e))
}
