// Package naming: names for library things (the Python package also plans
// where a download goes; that part stays with the download worker).
package naming

import "strings"

// CleanChannel: "Coldsteel - Topic" → "Coldsteel" (YouTube's auto-generated artist channels).
func CleanChannel(name string) string {
	return strings.TrimSuffix(name, " - Topic")
}
