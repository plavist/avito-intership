package intership

import "embed"

//go:embed web/swagger.html api/openapi.yml
var Assets embed.FS
