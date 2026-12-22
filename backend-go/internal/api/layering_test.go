package api

// tests/test_architecture.py's counterpart. There, only main.py imports the router modules; here, internal/api (the
// routes), internal/auth (the login guards), internal/apierr and internal/messages (the error answers) and cmd are the
// HTTP layer. Everything else is used by them and knows nothing of HTTP but a status code, so it also works outside a
// request (the reader of scanned photos runs in a goroutine of its own).

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/frankandreas/family-budget-dashboard/backend-go"

// httpPackages may import Huma and serve HTTP; cmd may too.
var httpPackages = []string{"internal/api", "internal/auth", "internal/apierr", "internal/messages"}

// testWorld builds the app for the tests of other packages, as Python's tests/ do with main: it is test code.
const testWorld = "internal/apitest"

// clientPackages call other servers: the AI service and the household inventory.
var clientPackages = []string{"internal/ai", "internal/inventory"}

// clientNames are what net/http offers for calling a server.
var clientNames = []string{"Client", "ErrUseLastResponse", "Header", "NewRequestWithContext", "Request", "Response",
	"RoundTripper", "Transport"}

// httpUses are what a file has to do with HTTP: the Huma and net/http packages it imports, "net/http.Name" for the
// names of net/http it uses besides status codes and methods, and the routes' package.
func httpUses(t *testing.T, name string, source any) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), name, source, 0)
	if err != nil {
		t.Fatal(err)
	}
	var uses []string
	local := ""
	for _, spec := range file.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case imported == "net/http":
			local = "http"
			if spec.Name != nil {
				local = spec.Name.Name
			}
			// Imported for its effect or without a name in front: what it is used for can't be told
			if local == "." || local == "_" {
				uses = append(uses, "net/http."+local)
			}
		case strings.HasPrefix(imported, "net/http/"), strings.HasPrefix(imported, "github.com/danielgtaylor/huma"),
			imported == module+"/internal/api":
			uses = append(uses, imported)
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		if selector, ok := node.(*ast.SelectorExpr); ok {
			if pkg, ok := selector.X.(*ast.Ident); ok && pkg.Name == local {
				used := selector.Sel.Name
				if !strings.HasPrefix(used, "Status") && !strings.HasPrefix(used, "Method") {
					uses = append(uses, "net/http."+used)
				}
			}
		}
		return true
	})
	return uses
}

// forbidden are the uses a package (its folder below the module) may not have.
func forbidden(pkg string, uses []string) []string {
	if pkg == testWorld || strings.HasPrefix(pkg, "cmd/") {
		return nil
	}
	var wrong []string
	for _, use := range uses {
		name, isName := strings.CutPrefix(use, "net/http.")
		switch {
		// The routes' package is cmd's alone to use
		case use == module+"/internal/api":
		case slices.Contains(httpPackages, pkg):
			continue
		case isName && slices.Contains(clientPackages, pkg) && slices.Contains(clientNames, name):
			continue
		}
		wrong = append(wrong, use)
	}
	return wrong
}

func TestOnlyAPIKnowsHTTP(t *testing.T) {
	const root = "../.."
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			return err
		}
		relative, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		pkg := path.Dir(filepath.ToSlash(relative))
		seen[pkg] = true
		if wrong := forbidden(pkg, httpUses(t, file, nil)); len(wrong) > 0 {
			slices.Sort(wrong)
			t.Errorf("%s knows HTTP without being the HTTP layer: %v", relative, slices.Compact(wrong))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A renamed folder would leave a line above allowing nothing, or a walk that found no code would allow everything
	for _, pkg := range slices.Concat(httpPackages, clientPackages, []string{testWorld, "cmd/family-budget"}) {
		if !seen[pkg] {
			t.Errorf("no code in %s", pkg)
		}
	}
}

// What the rule above looks for is seen in every form, and refused where it has to be.
func TestForbiddenHTTPUsesAreSeen(t *testing.T) {
	uses := httpUses(t, "x.go", `package x
import (
	web "net/http"
	_ "net/http/pprof"
	h "github.com/danielgtaylor/huma/v2"
	"`+module+`/internal/api"
)
var _ = []any{web.StatusOK, web.MethodGet, web.Client{}, web.Server{}}
`)
	routes := module + "/internal/api"
	all := []string{"net/http/pprof", "github.com/danielgtaylor/huma/v2", routes, "net/http.Client", "net/http.Server"}
	for pkg, want := range map[string][]string{
		"internal/money":      all,
		"internal/ai":         {"net/http/pprof", "github.com/danielgtaylor/huma/v2", routes, "net/http.Server"},
		"internal/auth":       {routes},
		"cmd/family-budget":   nil,
		"internal/apitest":    nil,
		"internal/inventory2": all,
	} {
		if got := forbidden(pkg, uses); !slices.Equal(got, want) {
			t.Errorf("%s: refused %v, want %v", pkg, got, want)
		}
	}
	for _, name := range []string{".", "_"} {
		uses := httpUses(t, "x.go", "package x\nimport "+name+" \"net/http\"\n")
		if len(forbidden("internal/ai", uses)) != 1 {
			t.Errorf("import %s \"net/http\" goes unseen", name)
		}
	}
}

// test_every_router_module_is_registered: every group of routes is put on the API.
func TestEveryRouterModuleIsRegistered(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var groups []string
	called := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.FuncDecl:
				if n.Recv != nil && strings.HasSuffix(n.Name.Name, "Routes") {
					groups = append(groups, n.Name.Name)
				}
			case *ast.CallExpr:
				if selector, ok := n.Fun.(*ast.SelectorExpr); ok {
					called[selector.Sel.Name] = true
				}
			}
			return true
		})
	}
	if len(groups) < 20 {
		t.Errorf("only the route groups %v", groups)
	}
	for _, group := range groups {
		if !called[group] {
			t.Errorf("%s is never called: its routes are not there", group)
		}
	}
}
