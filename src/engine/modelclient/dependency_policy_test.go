package modelclient

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestSubtitleModelDependencyPolicy pins the subtitle integration to the local
// model-center transport. It intentionally inspects production source rather
// than executing a model or treating a skipped real harness as a pass.
func TestSubtitleModelDependencyPolicy(t *testing.T) {
	_, current, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate dependency policy test")
	}
	root := filepath.Dir(current)
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	files = append(files,
		filepath.Clean(filepath.Join(root, "..", "..", "model_center", "internal", "runtimeadapter", "rewrite.go")),
		filepath.Clean(filepath.Join(root, "..", "..", "model_center", "internal", "upstream", "highlight", "scoring", "local_text.go")),
	)
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		lower := strings.ToLower(string(data))
		if strings.Contains(lower, "python") {
			t.Fatalf("Python model execution dependency in %s", path)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, data, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imported := range parsed.Imports {
			name, _ := strconv.Unquote(imported.Path.Value)
			cloud := []string{"openai", "anthropic", "azure", "aws-sdk", "boto", "google.golang.org/genai"}
			if name == "os/exec" {
				t.Fatalf("process execution dependency in %s", path)
			}
			for _, marker := range cloud {
				if strings.Contains(strings.ToLower(name), marker) {
					t.Fatalf("cloud provider dependency %q in %s", name, path)
				}
			}
		}
		ast.Inspect(parsed, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			value, _ := strconv.Unquote(literal.Value)
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(value)), "https://") {
				t.Errorf("direct HTTPS endpoint in %s", path)
			}
			return true
		})
	}
}
