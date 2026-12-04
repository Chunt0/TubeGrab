// Package internal holds TubeGrab's server, one package per area. They are
// layered, lowest first; a package imports only from packages above it in this
// list (layers_test.go checks it), so there are no cycles:
//
//	config   paths, formats, the lock shared with the download workers
//	meta     the .meta store: index.json, folders.json, per-video metadata
//	db       the SQLite library index: schema, connections, row output
//	api      HTTP: routes, compression, the built UI
//
// It mirrors the Python package's map in tubegrab/__init__.py, which the Go
// server replaces area by area; the download worker (tubegrab/worker.py, which
// runs yt-dlp) stays in Python.
package internal

// Layers is the order above, for layers_test.go.
var Layers = []string{"config", "meta", "db", "api"}
