package spatial

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAllRoutesDocumentedInOpenAPI enforces 1-to-1 parity between Handler.Routes()
// and api/openapi/spatial-engine.yaml without adding any third-party YAML dependency to go.mod.
func TestAllRoutesDocumentedInOpenAPI(t *testing.T) {
	specPath := filepath.Join("..", "..", "api", "openapi", "spatial-engine.yaml")
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read OpenAPI spec %s: %v", specPath, err)
	}

	docOps, opHasExample := parseOpenAPIOperations(string(raw))
	if len(docOps) == 0 {
		t.Fatal("parsed zero operations from spatial-engine.yaml")
	}

	api := NewAPI("SITE01", NewMemStore(), NewMemTierStore(), "")
	codeOps := map[string]bool{}
	for _, rt := range api.Routes() {
		key := rt.Method + " " + rt.Path
		codeOps[key] = true
		if !docOps[key] {
			t.Errorf("registered route %q is missing from api/openapi/spatial-engine.yaml", key)
		}
		if docOps[key] && !opHasExample[key] {
			t.Errorf("OpenAPI operation %q is missing an example", key)
		}
	}
	for key := range docOps {
		if !codeOps[key] {
			t.Errorf("OpenAPI operation %q is not registered in Handler.Routes()", key)
		}
	}
}

// parseOpenAPIOperations extracts top-level `paths:` entries (2-space indented path keys,
// 4-space indented HTTP methods) and tracks whether each operation block contains `example:`.
func parseOpenAPIOperations(yamlText string) (ops map[string]bool, hasExample map[string]bool) {
	ops = map[string]bool{}
	hasExample = map[string]bool{}
	methods := map[string]bool{"get": true, "post": true, "put": true, "patch": true, "delete": true}

	inPaths := false
	curPath := ""
	curOp := ""

	for _, line := range strings.Split(strings.ReplaceAll(yamlText, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 {
			inPaths = trimmed == "paths:"
			curPath, curOp = "", ""
			continue
		}
		if !inPaths {
			continue
		}
		if indent == 2 && strings.HasPrefix(trimmed, "/") && strings.HasSuffix(trimmed, ":") {
			curPath = strings.TrimSuffix(trimmed, ":")
			curOp = ""
			continue
		}
		if indent == 4 && curPath != "" && strings.HasSuffix(trimmed, ":") {
			m := strings.ToLower(strings.TrimSuffix(trimmed, ":"))
			if methods[m] {
				curOp = strings.ToUpper(m) + " " + curPath
				ops[curOp] = true
			}
			continue
		}
		if indent > 4 && curOp != "" && (strings.HasPrefix(trimmed, "example:") || strings.HasPrefix(trimmed, "examples:")) {
			hasExample[curOp] = true
		}
	}
	return ops, hasExample
}
