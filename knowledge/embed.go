// Package knowledge embeds the operational runbooks and historical incident
// write-ups that seed the assistant's retrieval index.
package knowledge

import "embed"

//go:embed docs/*.md incidents/*.md
var FS embed.FS
