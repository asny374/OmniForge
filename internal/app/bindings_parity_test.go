package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestE3WailsBindingParityWithGoService enforces zero signature drift between exported
// Wails RPC methods on *Service in internal/app/*.go and interface WailsServiceBinding
// in frontend/src/bridge/backend.ts (Engineering Item E3).
func TestE3WailsBindingParityWithGoService(t *testing.T) {
	// 1. Parse all non-test Go files in internal/app/ and collect exported *Service methods + param counts.
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read internal/app dir: %v", err)
	}
	goMethods := make(map[string]int)
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".go") || strings.HasSuffix(de.Name(), "_test.go") {
			continue
		}
		file, pErr := parser.ParseFile(fset, de.Name(), nil, 0)
		if pErr != nil {
			t.Fatalf("parse %s: %v", de.Name(), pErr)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 || !fn.Name.IsExported() {
				continue
			}
			recvType := exprIdentName(fn.Recv.List[0].Type)
			if recvType != "Service" {
				continue
			}
			paramCount := 0
			if fn.Type.Params != nil {
				for _, field := range fn.Type.Params.List {
					if len(field.Names) == 0 {
						paramCount++
					} else {
						paramCount += len(field.Names)
					}
				}
			}
			goMethods[fn.Name.Name] = paramCount
		}
	}
	if len(goMethods) < 100 {
		t.Fatalf("unexpectedly low Go *Service method count: %d", len(goMethods))
	}

	// 2. Parse frontend/src/bridge/backend.ts -> interface WailsServiceBinding { ... }
	backendTSPath := filepath.Join("..", "..", "frontend", "src", "bridge", "backend.ts")
	rawTS, err := os.ReadFile(backendTSPath)
	if err != nil {
		t.Fatalf("read %s: %v", backendTSPath, err)
	}
	tsMethods := parseTSInterfaceMethods(t, string(rawTS), "WailsServiceBinding")
	if len(tsMethods) < 100 {
		t.Fatalf("unexpectedly low WailsServiceBinding method count: %d", len(tsMethods))
	}

	// 3. Verify every frontend binding exists on Go *Service AND matches exact parameter count.
	var missingInGo []string
	var arityMismatches []string
	for name, tsArity := range tsMethods {
		goArity, exists := goMethods[name]
		if !exists {
			missingInGo = append(missingInGo, name)
			continue
		}
		if tsArity != goArity {
			arityMismatches = append(arityMismatches, name+"(ts="+itoa(tsArity)+", go="+itoa(goArity)+")")
		}
	}
	sort.Strings(missingInGo)
	sort.Strings(arityMismatches)
	if len(missingInGo) > 0 {
		t.Errorf("WailsServiceBinding declares methods missing from Go *Service: %v", missingInGo)
	}
	if len(arityMismatches) > 0 {
		t.Errorf("WailsServiceBinding parameter count drift vs Go *Service: %v", arityMismatches)
	}

	// 4. Enforce that every exported Go *Service method is either bound in WailsServiceBinding
	// or explicitly listed as a non-RPC lifecycle/wiring method or headless file-path variant.
	nonRPCAllowlist := map[string]bool{
		// Wails lifecycle hooks (called from main.go, not JS frontend)
		"Startup":     true,
		"Shutdown":    true,
		"BeforeClose": true,
		// Headless file-path variants whose *Dialog / *To / *WithOptions counterparts are bound in WailsServiceBinding
		"AuditFastbootHashes":         true,
		"BuildDiagnosticBundleZip":    true,
		"ExportDebloatPresetFile":     true,
		"ExportDeviceLogs":            true,
		"ExportFilteredDeviceLogs":    true,
		"ExportProjectAuditToFile":    true,
		"ExportRecipeFile":            true,
		"ExportSchemeFile":            true,
		"ExportSettingsMigrationPack": true,
		"ImportDebloatPresetFile":     true,
		"ImportRecipeFile":            true,
		"ImportSchemeFile":            true,
		"ImportSettingsMigrationPack": true,
		"LoadDeviceLogFile":           true,
		"RepackFastboot":              true,
		"UnpackPartition":             true,
	}
	var staleAllowlist []string
	for name := range nonRPCAllowlist {
		if _, exists := goMethods[name]; !exists {
			staleAllowlist = append(staleAllowlist, name)
		}
	}
	sort.Strings(staleAllowlist)
	if len(staleAllowlist) > 0 {
		t.Errorf("nonRPCAllowlist contains dead/renamed methods not on *Service: %v", staleAllowlist)
	}
	var missingInTS []string
	for name := range goMethods {
		if nonRPCAllowlist[name] {
			continue
		}
		if _, ok := tsMethods[name]; !ok {
			missingInTS = append(missingInTS, name)
		}
	}
	sort.Strings(missingInTS)
	if len(missingInTS) > 0 {
		t.Errorf("exported Go *Service RPCs missing from WailsServiceBinding (bind in backend.ts or explicitly allowlist): %v", missingInTS)
	}
}

func exprIdentName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return exprIdentName(t.X)
	}
	return ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

var tsMethodStartRe = regexp.MustCompile(`^\s*([A-Z][A-Za-z0-9_]*)\s*\(`)

func parseTSInterfaceMethods(t *testing.T, src, ifaceName string) map[string]int {
	t.Helper()
	marker := "interface " + ifaceName + " {"
	start := strings.Index(src, marker)
	if start < 0 {
		t.Fatalf("could not find %q in backend.ts", marker)
	}
	bodyStart := start + len(marker)
	depth := 1
	end := -1
	for i := bodyStart; i < len(src); i++ {
		if src[i] == '{' {
			depth++
		} else if src[i] == '}' {
			depth--
			if depth == 0 {
				end = i
				break
			}
		}
	}
	if end < 0 {
		t.Fatalf("unterminated interface %s", ifaceName)
	}
	body := src[bodyStart:end]
	out := make(map[string]int)
	i := 0
	for i < len(body) {
		// Skip whitespace and line comments
		for i < len(body) && (body[i] == ' ' || body[i] == '\t' || body[i] == '\r' || body[i] == '\n') {
			i++
		}
		if i+1 < len(body) && body[i] == '/' && body[i+1] == '/' {
			for i < len(body) && body[i] != '\n' {
				i++
			}
			continue
		}
		if i >= len(body) {
			break
		}
		sub := body[i:]
		m := tsMethodStartRe.FindStringSubmatchIndex(sub)
		if m == nil {
			// Advance to next line
			nl := strings.IndexByte(sub, '\n')
			if nl < 0 {
				break
			}
			i += nl + 1
			continue
		}
		name := sub[m[2]:m[3]]
		parenStart := i + m[1] - 1
		// Find matching ')'
		pDepth := 1
		j := parenStart + 1
		for j < len(body) && pDepth > 0 {
			switch body[j] {
			case '(':
				pDepth++
			case ')':
				pDepth--
			}
			j++
		}
		paramsStr := strings.TrimSpace(body[parenStart+1 : j-1])
		out[name] = countTopLevelTSParams(paramsStr)
		// Advance past terminating ';' at brace depth 0
		bDepth := 0
		for j < len(body) {
			if body[j] == '{' || body[j] == '<' {
				bDepth++
			} else if body[j] == '}' || body[j] == '>' {
				if bDepth > 0 {
					bDepth--
				}
			} else if body[j] == ';' && bDepth == 0 {
				j++
				break
			}
			j++
		}
		i = j
	}
	return out
}

func countTopLevelTSParams(params string) int {
	trimmed := strings.TrimSpace(params)
	if trimmed == "" {
		return 0
	}
	count := 0
	depth := 0
	hasToken := false
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		switch ch {
		case '(', '[', '{', '<':
			depth++
			hasToken = true
		case ')', ']', '}', '>':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 && hasToken {
				count++
				hasToken = false
			}
		case ' ', '\t', '\r', '\n':
		default:
			hasToken = true
		}
	}
	if hasToken {
		count++
	}
	return count
}
