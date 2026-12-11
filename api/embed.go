// Package api embeds the OpenAPI 3.1 specification for Project Sift.
package api

import _ "embed"

// OpenAPISpec contains the raw OpenAPI 3.1 YAML specification.
//
//go:embed openapi.yaml
var OpenAPISpec []byte

// SwaggerUIHTML contains the embedded Swagger UI HTML page served at /docs.
//
//go:embed swagger.html
var SwaggerUIHTML []byte
