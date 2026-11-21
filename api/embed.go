// Package apispec embeds the OpenAPI document.
package apispec

import _ "embed"

//go:embed openapi.yaml
var OpenAPI []byte
