// Package parsers is the list of the parser packages and grammars that the agent image has in
// /opt/qory/parsers, so that qory gets the same ones on a member's computer. The Dockerfile in
// the folder above reads the files in [Files]. It has the rest of the list too, and a test
// fails when the two differ.
package parsers

import "embed"

// Files are package.json and package-lock.json of the packages, and grammars.json.
//
//go:embed package.json package-lock.json grammars.json
var Files embed.FS

// Wasm is a file of a package: From in node_modules, and To in the folder of the grammars.
type Wasm struct{ From, To string }

// Grammars are the grammars from the packages in devDependencies of package.json, which go once
// the files are copied.
var Grammars = []Wasm{
	{"tree-sitter-c-sharp/tree-sitter-c_sharp.wasm", "csharp.wasm"},
	{"tree-sitter-go/tree-sitter-go.wasm", "go.wasm"},
	{"tree-sitter-java/tree-sitter-java.wasm", "java.wasm"},
	{"@tree-sitter-grammars/tree-sitter-kotlin/tree-sitter-kotlin.wasm", "kotlin.wasm"},
	{"tree-sitter-php/tree-sitter-php.wasm", "php.wasm"},
	{"tree-sitter-ruby/tree-sitter-ruby.wasm", "ruby.wasm"},
	{"tree-sitter-rust/tree-sitter-rust.wasm", "rust.wasm"},
}

// The Swift grammar, which npm does not have: its file in the folder of the grammars, its
// address and the SHA-256 of the file there.
const (
	Swift       = "swift.wasm"
	SwiftURL    = "https://github.com/alex-pinkus/tree-sitter-swift/releases/download/0.7.3/tree-sitter-swift.wasm"
	SwiftSHA256 = "0258a7ef17303a8079ffe0748b3583d59656b5c3e8653fca7b6451b3e6689eb2"
)
