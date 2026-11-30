//go:build windows || darwin

package detect

// macOS and Windows providers are planned for Phase 3 (SPEC §13); until then the
// daemon reports "unsupported platform" while CLI queries and MCP still work.
var factories = map[string]factory{}

var order = []string{}
