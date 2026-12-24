package api

// Every route there is, asked without a login.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// openRoutes answer without a login (spec "Logins and who sees what"; /openapi.json as in FastAPI). POST
// /api/v1/inbound has a secret of its own.
var openRoutes = []string{
	"GET /", "GET /health", "GET /openapi.json", "GET /api/v1/hub", "GET /api/v1/categories", "POST /api/v1/inbound",
}

var parameter = regexp.MustCompile(`\{[^}$]+\}`)

func TestOnlyTheseRoutesAreOpen(t *testing.T) {
	s, mux := build(Deps{})
	handler := s.handler(mux)
	closed := 0
	for _, route := range s.routes {
		method, path, _ := strings.Cut(route, " ")
		if path == "/{$}" {
			path = "/"
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, parameter.ReplaceAllString(path, "x"), nil))
		open := slices.Contains(openRoutes, method+" "+path)
		if !open {
			closed++
		}
		if open == (rec.Code == http.StatusUnauthorized) {
			t.Errorf("%s answers %d without a login", route, rec.Code)
		}
	}
	for _, want := range []string{"GET /openapi.json", "GET /api/v1/me", "PUT /api/v1/users/{user_id}"} {
		if !slices.Contains(s.routes, want) {
			t.Errorf("%s is not among the routes %v", want, s.routes)
		}
	}
	if closed < 10 {
		t.Errorf("only %d routes behind the login", closed)
	}
}

// A route put on the mux past server.handle and Huma would not be among s.routes above.
func TestNoRouteIsRegisteredUnseen(t *testing.T) {
	entries, err := fs.Glob(os.DirFS("."), "*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range entries {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Name.Name == "handle" {
				continue
			}
			ast.Inspect(function, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if receiver, isName := receiverName(selector, ok); isName && receiver == "mux" &&
					strings.HasPrefix(selector.Sel.Name, "Handle") && selector.Sel.Name != "Handler" {
					t.Errorf("%s: a route on the mux itself: use server.handle", set.Position(call.Pos()))
				}
				return true
			})
		}
	}
}

func receiverName(selector *ast.SelectorExpr, ok bool) (string, bool) {
	if !ok {
		return "", false
	}
	name, is := selector.X.(*ast.Ident)
	if !is {
		return "", false
	}
	return name.Name, true
}
