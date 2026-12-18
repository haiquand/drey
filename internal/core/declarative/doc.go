// Package declarative implements Drey's pure Bundle YAML v1 domain model.
//
// It covers the five declarative entity kinds (repositories, sources, backups,
// hooks and jobs), legacy single-Job YAML compatibility, the four-stage
// directory scanner/merger pipeline, secret value resolution abstraction and
// canonical YAML rendering. The package has no HTTP, SQLite, WebSocket or
// desktop-shell dependencies.
package declarative
