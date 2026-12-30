// Package delivery holds the delivery config that go-sing is built with.
package delivery

import _ "embed"

// BuiltIn is delivery_config.json as it was when go-sing was built. A build uses it unless it names a delivery
// config on a web server: a file that comes with the program cannot go missing, and the source shows what it holds.
//
//go:embed delivery_config.json
var BuiltIn []byte
