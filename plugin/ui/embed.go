//go:build !credential_ops_host_oauth

// Package ui provides the public, inert credential-ops browser application.
package ui

import "embed"

// Files contains static assets only; it does not contain credentials or state.
//
//go:embed index.html theme.js app.js client.js view.js login.js style.css workspace.js commands.js conversion.js markup.js tasks.js run-state.js manual-state.js directory-index.js rule-list.js evaluation.js format.js accounts.css subjects.js manual-commands.js account-view.js rule-reads.js logo.svg
var Files embed.FS
