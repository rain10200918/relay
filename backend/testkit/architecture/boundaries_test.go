// Check dependency directions against source instead of relying on folder names.
package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestBoundaries(t *testing.T) {
	roots := map[string][]string{
		"handler":    {"repository", "infrastructure", "bootstrap", "worker", "provider"},
		"service":    {"repository", "infrastructure", "bootstrap", "worker", "handler", "web", "router"},
		"worker":     {"repository", "infrastructure", "bootstrap", "handler", "web", "router"},
		"domain":     {"repository", "infrastructure", "bootstrap", "handler", "web", "router", "service", "worker"},
		"repository": {"handler", "service", "bootstrap", "worker", "web", "router"},
	}
	for layer, forbidden := range roots {
		t.Run(layer, func(t *testing.T) {
			base := os.DirFS("../../internal/" + layer)
			files := 0
			err := fs.WalkDir(base, ".", func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
					return nil
				}
				files++
				src, err := fs.ReadFile(base, path)
				if err != nil {
					return err
				}
				f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ImportsOnly)
				if err != nil {
					return err
				}
				for _, imp := range f.Imports {
					pkg, err := strconv.Unquote(imp.Path.Value)
					if err != nil {
						return err
					}
					for _, root := range forbidden {
						if strings.HasPrefix(pkg+"/", "relay/internal/"+root+"/") {
							t.Errorf("%s reaches into %s", path, pkg)
						}
					}
					if layer != "handler" && strings.HasPrefix(pkg, "github.com/gin-gonic/") {
						t.Errorf("%s imports HTTP framework", path)
					}
					if layer != "repository" {
						for _, driver := range []string{"github.com/jackc/", "github.com/minio/", "github.com/redis/", "github.com/rabbitmq/", "database/sql", "relay/internal/provider/starcreate"} {
							if strings.HasPrefix(pkg, driver) {
								t.Errorf("%s directly imports %s", path, pkg)
							}
						}
					}
				}
				return nil
			})
			if err != nil || files == 0 {
				t.Fatal(files, err)
			}
		})
	}
}
func TestProcessEntries(t *testing.T) {
	for _, name := range []string{"api", "admin", "worker", "transfer"} {
		if _, err := os.Stat(filepath.Join("../../cmd", name, "main.go")); err != nil {
			t.Fatal(err)
		}
	}
}
