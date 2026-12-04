package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
)

// A small argparse: subcommands, options anywhere among the arguments, long
// options by unique prefix, --opt=value, -nVALUE.

type opt struct {
	names   []string // "-d", "--description"
	kind    string   // bool, str, int, float, append
	def     any
	help    string
	metavar string
	choices []string
}

type pos struct {
	name    string
	nargs   string // "1", "*", "+"
	help    string
	choices []string
}

type command struct {
	name, help string
	opts       []opt
	pos        []pos
	exclusive  [][]string // options that can't go together
	run        func(a args)
}

type args map[string]any

func (a args) s(k string) string { s, _ := a[k].(string); return s }
func (a args) b(k string) bool   { b, _ := a[k].(bool); return b }
func (a args) list(k string) []string {
	l, _ := a[k].([]string)
	return l
}
func (a args) has(k string) bool { return a[k] != nil }
func (a args) i(k string) int    { i, _ := a[k].(int); return i }
func (a args) f(k string) float64 {
	f, _ := a[k].(float64)
	return f
}

func (o opt) dest() string {
	n := o.names[len(o.names)-1]
	return strings.ReplaceAll(strings.TrimLeft(n, "-"), "-", "_")
}

func (c *command) usage() string {
	var parts []string
	for _, o := range c.opts {
		p := o.names[0]
		if o.kind != "bool" {
			p += " " + o.meta()
		}
		parts = append(parts, "["+p+"]")
	}
	for _, p := range c.pos {
		switch p.nargs {
		case "*":
			parts = append(parts, "["+p.name+" ...]")
		case "+":
			parts = append(parts, p.name+" ["+p.name+" ...]")
		default:
			parts = append(parts, p.name)
		}
	}
	return "usage: tg " + c.name + " " + strings.Join(parts, " ")
}

func (o opt) meta() string {
	if o.metavar != "" {
		return o.metavar
	}
	if len(o.choices) > 0 {
		return "{" + strings.Join(o.choices, ",") + "}"
	}
	return strings.ToUpper(o.dest())
}

func (c *command) printHelp(w io.Writer) {
	fmt.Fprintln(w, c.usage())
	fmt.Fprintf(w, "\n%s\n", c.help)
	if len(c.pos) > 0 {
		fmt.Fprintln(w, "\npositional arguments:")
		for _, p := range c.pos {
			name := p.name
			if len(p.choices) > 0 {
				name = "{" + strings.Join(p.choices, ",") + "}"
			}
			fmt.Fprintln(w, strings.TrimRight(fmt.Sprintf("  %-24s %s", name, p.help), " "))
		}
	}
	fmt.Fprintln(w, "\noptions:")
	fmt.Fprintf(w, "  %-24s %s\n", "-h, --help", "show this help message and exit")
	for _, o := range c.opts {
		names := strings.Join(o.names, ", ")
		if o.kind != "bool" {
			names += " " + o.meta()
		}
		line := fmt.Sprintf("  %-24s %s", names, o.help)
		if len(names) > 24 && o.help != "" {
			line = fmt.Sprintf("  %s\n  %-24s %s", names, "", o.help)
		}
		fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
}

func (c *command) fail(msg string) {
	fmt.Fprintf(os.Stderr, "%s\ntg %s: error: %s\n", c.usage(), c.name, msg)
	exit(2)
}

func (c *command) find(name string) *opt {
	var hits []*opt
	for i := range c.opts {
		for _, n := range c.opts[i].names {
			if n == name {
				return &c.opts[i]
			}
			if strings.HasPrefix(name, "--") && strings.HasPrefix(n, name) {
				hits = append(hits, &c.opts[i])
			}
		}
	}
	if len(hits) == 1 {
		return hits[0]
	}
	if len(hits) > 1 {
		c.fail("ambiguous option: " + name)
	}
	return nil
}

func isNumber(s string) bool { _, err := strconv.ParseFloat(s, 64); return err == nil }

func (c *command) parse(argv []string) args {
	a := args{}
	for _, o := range c.opts {
		a[o.dest()] = o.def
		if o.kind == "bool" {
			a[o.dest()] = false
		}
	}
	var positional []string
	set := func(o *opt, v string) {
		if len(o.choices) > 0 && !slices.Contains(o.choices, v) {
			c.fail(fmt.Sprintf("argument %s: invalid choice: '%s' (choose from %s)", o.names[len(o.names)-1], v,
				"'"+strings.Join(o.choices, "', '")+"'"))
		}
		switch o.kind {
		case "int":
			n, err := strconv.Atoi(v)
			if err != nil {
				c.fail(fmt.Sprintf("argument %s: invalid int value: '%s'", o.names[len(o.names)-1], v))
			}
			a[o.dest()] = n
		case "float":
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				c.fail(fmt.Sprintf("argument %s: invalid float value: '%s'", o.names[len(o.names)-1], v))
			}
			a[o.dest()] = f
		case "append":
			a[o.dest()] = append(a.list(o.dest()), v)
		default:
			a[o.dest()] = v
		}
	}
	given := map[string]bool{}
	for i := 0; i < len(argv); i++ {
		t := argv[i]
		if t == "--" {
			positional = append(positional, argv[i+1:]...)
			break
		}
		if t == "-" || !strings.HasPrefix(t, "-") || isNumber(t) {
			positional = append(positional, t)
			continue
		}
		if t == "-h" || t == "--help" {
			c.printHelp(out)
			exit(0)
		}
		name, value, hasValue := t, "", false
		if strings.HasPrefix(t, "--") {
			name, value, hasValue = strings.Cut(t, "=")
		} else if len(t) > 2 {
			name, value, hasValue = t[:2], t[2:], true
		}
		o := c.find(name)
		if o == nil {
			c.fail("unrecognized arguments: " + t)
		}
		given[o.dest()] = true
		if o.kind == "bool" {
			if hasValue && strings.HasPrefix(t, "--") {
				c.fail(fmt.Sprintf("argument %s: ignored explicit argument '%s'", o.names[len(o.names)-1], value))
			}
			a[o.dest()] = true
			continue
		}
		if !hasValue {
			if i+1 >= len(argv) || (strings.HasPrefix(argv[i+1], "-") && argv[i+1] != "-" && !isNumber(argv[i+1])) {
				c.fail(fmt.Sprintf("argument %s: expected one argument", strings.Join(o.names, "/")))
			}
			i++
			value = argv[i]
		}
		set(o, value)
	}
	for _, group := range c.exclusive {
		var on []string
		for _, d := range group {
			if given[d] {
				on = append(on, "--"+strings.ReplaceAll(d, "_", "-"))
			}
		}
		if len(on) > 1 {
			c.fail(fmt.Sprintf("argument %s: not allowed with argument %s", on[1], on[0]))
		}
	}
	// positionals: the fixed ones in order, a variadic one takes the rest
	fixed := 0
	for _, p := range c.pos {
		if p.nargs == "1" {
			fixed++
		}
	}
	var missing []string
	for _, p := range c.pos {
		switch p.nargs {
		case "1":
			if len(positional) == 0 {
				missing = append(missing, p.name)
				continue
			}
			v := positional[0]
			positional = positional[1:]
			if len(p.choices) > 0 && !slices.Contains(p.choices, v) {
				c.fail(fmt.Sprintf("argument %s: invalid choice: '%s' (choose from '%s')", p.name, v, strings.Join(p.choices, "', '")))
			}
			a[p.name] = v
			fixed--
		default:
			n := max(0, len(positional)-fixed)
			if p.nargs == "+" && n == 0 {
				missing = append(missing, p.name)
			}
			a[p.name] = append([]string{}, positional[:n]...)
			positional = positional[n:]
		}
	}
	if len(missing) > 0 {
		c.fail("the following arguments are required: " + strings.Join(missing, ", "))
	}
	if len(positional) > 0 {
		c.fail("unrecognized arguments: " + strings.Join(positional, " "))
	}
	return a
}
