package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The packages whose messages reach the UI: the API, and the errors it passes on from compose files, DNS
// providers, registries and agents.
var messageDirs = []string{".", "../compose", "../dns", "../registry", "../agent"}

// Files whose text is not sent back to a request: events stored in the database, Discord and webhook
// notifications, logs (out of scope, they stay in French).
var notReplies = []string{"events.go", "containers.go", "notify.go", "bind_notifications.go", "discordbot.go"}

// TestMessagesHaveEnglish checks that every message the UI may show has an English entry: what is passed to
// writeError and the other places that answer a request, error texts, and the problems of compose files.
func TestMessagesHaveEnglish(t *testing.T) {
	var missing []string
	for _, msg := range serverMessages(t) {
		if _, ok := messagesEN[msg.format]; !ok && !translatedByParts(msg.format) {
			missing = append(missing, msg.pos+": "+strconv.Quote(msg.format))
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Errorf("%d message(s) without English in messages_en.go:\n%s", len(missing), strings.Join(missing, "\n"))
	}
}

func TestEnglishMessagesKeepTheirValues(t *testing.T) {
	verbs := func(s string) []string {
		var out []string
		for _, m := range verbPattern.FindAllStringSubmatch(s, -1) {
			out = append(out, m[0][len(m[0])-1:])
		}
		slices.Sort(out)
		return out
	}
	for fr, en := range messagesEN {
		if strings.TrimSpace(en) == "" {
			t.Errorf("%q has an empty English", fr)
		}
		if !slices.Equal(verbs(fr), verbs(en)) {
			t.Errorf("%q → %q: the values differ", fr, en)
		}
	}
}

// translatedByParts tells whether broader formats (e.g. "%s : %s") translate every French part of format.
func translatedByParts(format string) bool {
	en := tr("en", sample(format))
	for _, part := range verbPattern.Split(format, -1) {
		part = strings.Trim(part, " :;,.()«»")
		if regexp.MustCompile(`\pL{2}`).MatchString(part) && strings.Contains(en, part) {
			return false
		}
	}
	return true
}

// sample fills a format with values, so a message covered by a broader format (e.g. "%s : %s") counts.
func sample(format string) string {
	return verbPattern.ReplaceAllStringFunc(format, func(v string) string {
		if strings.HasSuffix(v, "d") {
			return "7"
		}
		return "x"
	})
}

type serverMessage struct{ pos, format string }

func serverMessages(t *testing.T) []serverMessage {
	t.Helper()
	var out []serverMessage
	fset := token.NewFileSet()
	for _, dir := range messageDirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, path := range files {
			name := filepath.Base(path)
			if strings.HasSuffix(name, "_test.go") || (dir == "." && slices.Contains(notReplies, name)) || name == "messages_en.go" {
				continue
			}
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			f, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				t.Fatal(err)
			}
			add := func(n ast.Node, e ast.Expr, onlyFrench bool) {
				format, ok := messageFormat(e)
				if !ok || !regexp.MustCompile(`[\p{L}]{2}`).MatchString(verbPattern.ReplaceAllString(format, "")) {
					return
				}
				if onlyFrench && !looksFrench(format) {
					return
				}
				p := fset.Position(n.Pos())
				out = append(out, serverMessage{filepath.Base(dir) + "/" + name + ":" + strconv.Itoa(p.Line), format})
			}
			// Topology: every French text of the file is a step or a diagnosis shown as is.
			everyText := name == "topology.go"
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					full := callName(n)
					switch full[strings.LastIndex(full, ".")+1:] {
					case "writeError":
						if len(n.Args) == 3 {
							add(n, n.Args[2], false)
						}
					case "terminalExit":
						add(n, n.Args[len(n.Args)-1], false)
					case "line": // the end of an agent's log stream (agent/run.go)
						if len(n.Args) == 3 {
							add(n, n.Args[0], true)
						}
					case "New", "Errorf", "errGpu":
						if len(n.Args) > 0 && (full == "errors.New" || full == "fmt.Errorf" || full == "errGpu") {
							add(n, n.Args[0], true)
						}
					case "errorf":
						if len(n.Args) > 1 {
							add(n, n.Args[1], false)
						}
					}
				case *ast.CompositeLit:
					typ := exprName(n.Type)
					for i, el := range n.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							if slices.Contains([]string{"Message", "Error", "Help", "Label", "Placeholder", "Warning", "Detail", "Title", "Note"}, exprName(kv.Key)) {
								add(kv, kv.Value, true)
							}
						} else if i == 0 && (typ == "badRequest" || typ == "errGpu") {
							add(el, el, false)
						}
					}
				case *ast.ReturnStmt:
					for _, r := range n.Results {
						add(r, r, true)
					}
				case *ast.AssignStmt:
					for i, lhs := range n.Lhs {
						name := exprName(lhs)
						name = name[strings.LastIndex(name, ".")+1:]
						if i < len(n.Rhs) && (everyText || slices.Contains([]string{"msg", "kept", "reason", "help", "word", "hint", "detail", "registryMessage", "Detail", "ReachDetail", "Error", "Note", "Message", "Warning", "Help", "Title"}, name)) {
							add(n.Rhs[i], n.Rhs[i], true)
						}
					}
				case *ast.BinaryExpr, *ast.BasicLit:
					if everyText {
						add(n, n.(ast.Expr), true)
						return false
					}
				}
				return true
			})
		}
	}
	return out
}

// messageFormat turns a message expression into its format: literals stay, values become %s.
func messageFormat(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		x, okx := messageFormat(e.X)
		y, oky := messageFormat(e.Y)
		if !okx && !oky {
			return "", false
		}
		if !okx {
			x = "%s"
		}
		if !oky {
			y = "%s"
		}
		return x + y, true
	case *ast.CallExpr:
		if n := callName(e); (n == "fmt.Sprintf" || n == "fmt.Errorf") && len(e.Args) > 0 {
			return messageFormat(e.Args[0])
		} else if n == "tr" && len(e.Args) == 2 {
			return messageFormat(e.Args[1])
		}
	case *ast.ParenExpr:
		return messageFormat(e.X)
	}
	return "", false
}

var frenchWords = regexp.MustCompile(`(?i)[àâçéèêëîïôûùœ]|\s:\s|\b(de|le|la|les|du|des|un|une|est|pas|et|ou|pour|sur|dans|avec|au|aux|ce|cette|ses|son|sa|invalide|inconnu|inconnue|introuvable|obligatoire|refusé|non|ligne|projet|nom)\b`)

func looksFrench(s string) bool { return frenchWords.MatchString(s) }

func callName(c *ast.CallExpr) string { return exprName(c.Fun) }

func exprName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		if x := exprName(e.X); x != "" {
			return x + "." + e.Sel.Name
		}
		return e.Sel.Name
	}
	return ""
}
