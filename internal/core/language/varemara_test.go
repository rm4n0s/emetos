package language

import (
	"strings"
	"testing"

	"github.com/rm4n0s/emetos/internal/core/textmate"
)

// TestTheVaremaraGrammar tokenizes lines of Varemara (the language of extensions/varemara) with the bundled grammar, and checks
// the scopes of what Varemara adds to Go: cant and grows with their tags, fail and grow with a tag, route literals, [dynamic]T,
// context, the predeclared names and the //vare: directives; and Go's literals.
func TestTheVaremaraGrammar(t *testing.T) {
	r, err := Bundled()
	if err != nil {
		t.Fatal(err)
	}
	g, err := r.NewGrammar("varemara", nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		line string
		want []string // text|last scope, skipping the text that has no scope but the source's
	}{
		{"//vare:link -lsqlite3", []string{
			"//|punctuation.definition.directive.varemara", "vare:link|keyword.control.directive.varemara", " -lsqlite3|meta.directive.arguments.varemara"}},
		{"package main // the program", []string{
			"package|keyword.other.package.varemara", "main|entity.name.type.package.varemara",
			"//|punctuation.definition.comment.varemara", " the program|comment.line.double-slash.varemara"}},
		{"func f1() cant AccountIsEmpty, InvestmentLost {", []string{
			"func|storage.type.function.varemara", "f1|entity.name.function.varemara", "cant|storage.modifier.varemara",
			"AccountIsEmpty|entity.name.type.tag.varemara", ",|punctuation.separator.varemara", "InvestmentLost|entity.name.type.tag.varemara"}},
		{`fail AccountIsEmpty("empty", n: 0x1F)`, []string{
			"fail|keyword.control.varemara", "AccountIsEmpty|entity.name.type.tag.varemara",
			`"|punctuation.definition.string.begin.varemara`, "empty|string.quoted.double.varemara", `"|punctuation.definition.string.end.varemara`,
			",|punctuation.separator.varemara", ":|punctuation.separator.colon.varemara", "0x1F|constant.numeric.integer.hexadecimal.varemara"}},
		{"fail err", []string{"fail|keyword.control.varemara"}},
		{"func (o *Orc) hurt() grows Damaged {", []string{
			"func|storage.type.function.varemara", "*|keyword.operator.arithmetic.varemara", "hurt|entity.name.function.varemara",
			"grows|storage.modifier.varemara", "Damaged|entity.name.type.tag.varemara"}},
		{"resume p { grow Damaged(hp: 3) }", []string{
			"resume|keyword.control.varemara", "grow|keyword.control.varemara", "Damaged|entity.name.type.tag.varemara",
			":|punctuation.separator.colon.varemara", "3|constant.numeric.integer.decimal.varemara"}},
		{"case f4->f2->f1.AccountIsEmpty:", []string{
			"case|keyword.control.varemara", "f4|entity.name.function.route.varemara", "->|keyword.operator.route.varemara",
			"f2|entity.name.function.route.varemara", "->|keyword.operator.route.varemara", "f1|entity.name.function.route.varemara",
			".|punctuation.accessor.varemara", "AccountIsEmpty|entity.name.function.route.varemara", ":|punctuation.separator.colon.varemara"}},
		{"var xs [dynamic]int = make([dynamic]int, 0, context.allocator)", []string{
			"var|storage.type.varemara", "dynamic|storage.modifier.dynamic.varemara", "int|support.type.builtin.varemara",
			"=|keyword.operator.assignment.varemara", "make|support.function.builtin.varemara", "dynamic|storage.modifier.dynamic.varemara",
			"int|support.type.builtin.varemara", ",|punctuation.separator.varemara", "0|constant.numeric.integer.decimal.varemara",
			",|punctuation.separator.varemara", "context|variable.language.context.varemara", ".|punctuation.accessor.varemara"}},
		{"type Reader interface { Read(p []byte) int cant EOF }", []string{
			"type|storage.type.type.varemara", "Reader|entity.name.type.varemara", "interface|storage.type.varemara",
			"Read|entity.name.function.call.varemara", "byte|support.type.builtin.varemara", "int|support.type.builtin.varemara",
			"cant|storage.modifier.varemara", "EOF|entity.name.type.tag.varemara"}},
		{"p := here(); branch(`Chasing`); try save(p, nil)", []string{
			":=|keyword.operator.assignment.declaration.varemara", "here|support.function.builtin.varemara", ";|punctuation.terminator.varemara",
			"branch|support.function.builtin.varemara", "`|punctuation.definition.string.begin.varemara", "Chasing|string.quoted.raw.varemara",
			"`|punctuation.definition.string.end.varemara", ";|punctuation.terminator.varemara", "try|keyword.control.varemara",
			"save|entity.name.function.call.varemara", ",|punctuation.separator.varemara", "nil|constant.language.varemara"}},
		{`x := '\n' + 0b10 + 0o7 + 1_000 + .5 + 1.5e3 + 0x1p-2`, []string{
			":=|keyword.operator.assignment.declaration.varemara", "'|punctuation.definition.string.begin.varemara",
			`\n|constant.character.escape.varemara`, "'|punctuation.definition.string.end.varemara",
			"+|keyword.operator.arithmetic.varemara", "0b10|constant.numeric.integer.binary.varemara",
			"+|keyword.operator.arithmetic.varemara", "0o7|constant.numeric.integer.octal.varemara",
			"+|keyword.operator.arithmetic.varemara", "1_000|constant.numeric.integer.decimal.varemara",
			"+|keyword.operator.arithmetic.varemara", ".5|constant.numeric.float.decimal.varemara",
			"+|keyword.operator.arithmetic.varemara", "1.5e3|constant.numeric.float.decimal.varemara",
			"+|keyword.operator.arithmetic.varemara", "0x1p-2|constant.numeric.float.hexadecimal.varemara"}},
		{`"a\tb\q"`, []string{
			`"|punctuation.definition.string.begin.varemara`, "a|string.quoted.double.varemara", `\t|constant.character.escape.varemara`,
			"b|string.quoted.double.varemara", `\q|invalid.illegal.unknown-escape.varemara`, `"|punctuation.definition.string.end.varemara`}},
	}
	for _, tc := range tests {
		t.Run(tc.line, func(t *testing.T) {
			if got := lastScopes(g.TokenizeLine(tc.line, nil, 0).Tokens, tc.line, "source.varemara"); strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("tokens\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

// TestTheVaremaraGrammarCarriesABlockCommentAndARawStringOverLines checks the two tokens of Varemara that span lines.
func TestTheVaremaraGrammarCarriesABlockCommentAndARawStringOverLines(t *testing.T) {
	r, err := Bundled()
	if err != nil {
		t.Fatal(err)
	}
	g, err := r.NewGrammar("varemara", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := tokensOf(g, "/* a", "b */ s := `x", "y` + 1")
	want := [][]string{
		{"/*|source.varemara comment.block.varemara punctuation.definition.comment.begin.varemara", " a|source.varemara comment.block.varemara"},
		{"b |source.varemara comment.block.varemara", "*/|source.varemara comment.block.varemara punctuation.definition.comment.end.varemara"},
		{"y|source.varemara string.quoted.raw.varemara", "`|source.varemara string.quoted.raw.varemara punctuation.definition.string.end.varemara",
			" |source.varemara", "+|source.varemara keyword.operator.arithmetic.varemara", " |source.varemara", "1|source.varemara constant.numeric.integer.decimal.varemara"},
	}
	for i, w := range want {
		if strings.Join(got[i][:len(w)], "\n") != strings.Join(w, "\n") {
			t.Errorf("line %d: tokens\n%s\nwant to start with\n%s", i, strings.Join(got[i], "\n"), strings.Join(w, "\n"))
		}
	}
}

// TestTheVareModGrammar tokenizes a vare.mod file: its comments and the module line.
func TestTheVareModGrammar(t *testing.T) {
	r, err := Bundled()
	if err != nil {
		t.Fatal(err)
	}
	g, err := r.NewGrammar("vare.mod", nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		line string
		want []string
	}{
		{"// the module", []string{"//|punctuation.definition.comment.vare.mod", " the module|comment.line.double-slash.vare.mod"}},
		{"module github.com/rm4n0s/app", []string{"module|keyword.other.module.vare.mod", "github.com/rm4n0s/app|string.unquoted.module-path.vare.mod"}},
		{"module std // the library", []string{"module|keyword.other.module.vare.mod", "std|string.unquoted.module-path.vare.mod",
			"//|punctuation.definition.comment.vare.mod", " the library|comment.line.double-slash.vare.mod"}},
	}
	for _, tc := range tests {
		t.Run(tc.line, func(t *testing.T) {
			if got := lastScopes(g.TokenizeLine(tc.line, nil, 0).Tokens, tc.line, "source.vare.mod"); strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("tokens\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

// TestVaremaraFilesAreDetectedAndIndentWithTabs checks the files the pack claims (a vare.mod is not XML, which claims .mod),
// the comments of its language configurations and that Varemara indents with tabs, as its own sources do.
func TestVaremaraFilesAreDetectedAndIndentWithTabs(t *testing.T) {
	r, err := Bundled()
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"/m/main.vare": "varemara", "/m/repo_test.vare": "varemara", "/m/os_linux.vare": "varemara", "/m/vare.mod": "vare.mod", "/m/VARE.MOD": "vare.mod",
		"/m/schema.mod": "xml",
	} {
		if got := r.Detect(file, ""); got != want {
			t.Errorf("Detect(%q) = %q, want %q", file, got, want)
		}
	}
	for _, id := range []string{"varemara", "vare.mod"} {
		c := r.Configuration(id)
		if c == nil || c.Comments == nil || c.Comments.LineComment != "//" {
			t.Errorf("%s: configuration %+v", id, c)
		}
	}
	if got := r.ConfigurationDefaults()["varemara"]["editor.insertSpaces"]; got != false {
		t.Errorf("[varemara] editor.insertSpaces = %v", got)
	}
}

// lastScopes gives text|last scope for each token of a line, leaving out the tokens whose only scope is the grammar's (root).
func lastScopes(toks []textmate.Token, line, root string) []string {
	var out []string
	for _, tok := range toks {
		names := tok.Scopes.Names()
		if names[len(names)-1] == root {
			continue
		}
		out = append(out, line[tok.Start:tok.End]+"|"+names[len(names)-1])
	}
	return out
}
