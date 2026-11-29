module github.com/Cengyj/cpa-credential-ops/tools/local-state-upgrade

go 1.26.10

require (
	github.com/Cengyj/cpa-credential-ops/plugin v0.0.0
	github.com/MoeForge/moego v0.1.0-alpha.4
	github.com/google/uuid v1.6.0
	go.etcd.io/bbolt v1.5.0
)

require golang.org/x/sys v0.48.0 // indirect

replace github.com/Cengyj/cpa-credential-ops/plugin => ../../plugin

replace github.com/router-for-me/CLIProxyAPI/v8 => ../../workspaces/CLIProxyAPI-official

replace github.com/MoeForge/moego v0.1.0-alpha.1 => github.com/router-for-me/moego v0.1.2
