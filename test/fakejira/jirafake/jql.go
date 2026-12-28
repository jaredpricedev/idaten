package jirafake

// Enough JQL: comparisons joined by AND, OR, NOT and brackets, then ORDER BY.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type token struct {
	s      string
	quoted bool
}

func lex(q string) (out []token) {
	r := []rune(q)
	for i := 0; i < len(r); {
		c := r[i]
		switch {
		case unicode.IsSpace(c):
			i++
		case c == '"' || c == '\'':
			var b strings.Builder
			for i++; i < len(r) && r[i] != c; i++ {
				if r[i] == '\\' && i+1 < len(r) {
					i++
				}
				b.WriteRune(r[i])
			}
			i++
			out = append(out, token{b.String(), true})
		case strings.ContainsRune("(),", c):
			out = append(out, token{s: string(c)})
			i++
		case strings.ContainsRune("=!<>~", c):
			j := i + 1
			for j < len(r) && strings.ContainsRune("=~", r[j]) {
				j++
			}
			out = append(out, token{s: string(r[i:j])})
			i = j
		default:
			j := i
			for j < len(r) && !unicode.IsSpace(r[j]) && !strings.ContainsRune("(),=!<>~\"'", r[j]) {
				j++
			}
			// currentUser() is one value.
			s := string(r[i:j])
			if j+1 < len(r) && r[j] == '(' && r[j+1] == ')' {
				s, j = s+"()", j+2
			}
			out = append(out, token{s: s})
			i = j
		}
	}
	return out
}

type match func(*issue) bool

type parser struct {
	t    []token
	i    int
	me   *user
	err  error
	keys []string // every key the query names
}

func (p *parser) is(word string) bool {
	if p.i < len(p.t) && !p.t[p.i].quoted && strings.EqualFold(p.t[p.i].s, word) {
		p.i++
		return true
	}
	return false
}
func (p *parser) next() string {
	if p.i >= len(p.t) {
		p.fail("The JQL query ends too early.")
		return ""
	}
	p.i++
	return p.t[p.i-1].s
}
func (p *parser) fail(f string, a ...any) {
	if p.err == nil {
		p.err = fmt.Errorf(f, a...)
	}
}

func (p *parser) or() match {
	m := p.and()
	for p.is("or") {
		a, b := m, p.and()
		m = func(i *issue) bool { return a(i) || b(i) }
	}
	return m
}
func (p *parser) and() match {
	m := p.term()
	for p.is("and") {
		a, b := m, p.term()
		m = func(i *issue) bool { return a(i) && b(i) }
	}
	return m
}

func (p *parser) term() match {
	none := func(*issue) bool { return false }
	if p.is("not") {
		m := p.term()
		return func(i *issue) bool { return !m(i) }
	}
	if p.is("(") {
		m := p.or()
		if !p.is(")") {
			p.fail("Expecting ')' in the JQL query.")
		}
		return m
	}
	field := strings.ToLower(p.next())
	op := strings.ToLower(p.next())
	if op == "not" && p.is("in") {
		op = "not in"
	}
	if op == "is" {
		not := p.is("not")
		p.next() // EMPTY
		get := p.field(field)
		return func(i *issue) bool { return (get(i)[0] == "") != not }
	}
	var values []string
	if op == "in" || op == "not in" {
		if !p.is("(") {
			p.fail("Expecting '(' after IN.")
			return none
		}
		for p.err == nil && !p.is(")") {
			values = append(values, p.next())
			p.is(",")
		}
	} else {
		values = []string{p.next()}
	}
	if p.err != nil {
		return none
	}
	for n, v := range values {
		if strings.EqualFold(v, "currentUser()") {
			values[n] = p.me.name
		}
	}
	switch field {
	case "updated", "created":
		d, err := relative(values[0])
		if err != nil {
			p.fail("Date value '%s' for field '%s' is invalid.", values[0], field)
			return none
		}
		return func(i *issue) bool {
			at := i.updated
			if field == "created" {
				at = i.created
			}
			if strings.HasPrefix(op, ">") {
				return !at.Before(d)
			}
			return !at.After(d)
		}
	case "key", "issuekey", "issue", "id":
		for _, v := range values {
			p.keys = append(p.keys, strings.ToUpper(v))
		}
	}
	get := p.field(field)
	return func(i *issue) bool {
		have := get(i)
		hit := slices.ContainsFunc(have, func(h string) bool {
			return slices.ContainsFunc(values, func(v string) bool {
				if op == "~" {
					return strings.Contains(strings.ToLower(h), strings.ToLower(strings.TrimSuffix(v, "*")))
				}
				return strings.EqualFold(h, v)
			})
		})
		if op == "!=" || op == "not in" || op == "!~" {
			return !hit
		}
		return hit
	}
}

func (p *parser) field(name string) func(*issue) []string {
	one := func(f func(*issue) string) func(*issue) []string {
		return func(i *issue) []string { return []string{f(i)} }
	}
	switch name {
	case "key", "issuekey", "issue", "id":
		return one(func(i *issue) string { return i.key })
	case "project":
		return one(func(i *issue) string { return i.project })
	case "status":
		return one(func(i *issue) string { return i.status })
	case "statuscategory":
		return func(i *issue) []string {
			return []string{statuses[i.status].key, statuses[i.status].name}
		}
	case "assignee":
		return one(func(i *issue) string { return i.assignee })
	case "reporter":
		return one(func(i *issue) string { return i.reporter })
	case "resolution":
		return func(i *issue) []string {
			if i.resolution == "" {
				return []string{"", "Unresolved"}
			}
			return []string{i.resolution}
		}
	case "labels":
		return func(i *issue) []string { return append([]string{""}, i.labels...)[min(len(i.labels), 1):] }
	case "issuetype", "type":
		return one(func(i *issue) string { return i.kind })
	case "priority":
		return one(func(i *issue) string { return i.priority })
	case "summary":
		return one(func(i *issue) string { return i.summary })
	case "text":
		return one(func(i *issue) string { return i.summary + " " + i.description })
	case "epic link":
		return one(func(i *issue) string { return i.epic })
	}
	p.fail("Field '%s' does not exist or you do not have permission to view it.", name)
	return one(func(*issue) string { return "" })
}

func relative(v string) (time.Time, error) {
	v = strings.TrimPrefix(v, "-")
	unit := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour}
	if len(v) > 1 {
		if u, ok := unit[v[len(v)-1]]; ok {
			n, err := strconv.Atoi(v[:len(v)-1])
			return time.Now().Add(-time.Duration(n) * u), err
		}
	}
	return time.Parse(time.DateOnly, v)
}

// compile returns the filter, the sort order and the keys named.
func compile(q string, me *user) (match, func(a, b *issue) int, []string, error) {
	p := &parser{t: lex(q), me: me}
	m := match(func(*issue) bool { return true })
	order := func(a, b *issue) int { return a.seq - b.seq }
	if p.i < len(p.t) && !strings.EqualFold(p.t[0].s, "order") {
		m = p.or()
	}
	if p.is("order") {
		p.is("by")
		field := strings.ToLower(p.next())
		desc := p.is("desc")
		if !desc {
			p.is("asc")
		}
		base := order
		switch field {
		case "updated":
			order = func(a, b *issue) int { return a.updated.Compare(b.updated) }
		case "created":
			order = func(a, b *issue) int { return a.created.Compare(b.created) }
		case "priority":
			rank := func(i *issue) int { return slices.Index(priorities, i.priority) }
			order = func(a, b *issue) int { return rank(b) - rank(a) }
		case "rank", "key":
			order = base
		default:
			p.fail("Field '%s' does not exist or you do not have permission to view it.", field)
		}
		if desc {
			up := order
			order = func(a, b *issue) int { return up(b, a) }
		}
		p.i = len(p.t)
	}
	if p.i < len(p.t) {
		p.fail("Error in the JQL query: unexpected '%s'.", p.t[p.i].s)
	}
	return m, order, p.keys, p.err
}
