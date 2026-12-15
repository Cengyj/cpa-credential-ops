package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Cengyj/cpa-credential-ops/plugin/quality"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestSidebarLogoIsAStaticPluginResource(t *testing.T) {
	meta := registration().(map[string]any)["metadata"].(pluginapi.Metadata)
	if meta.Logo != "/v0/resource/plugins/credential-ops/logo.svg" {
		t.Fatalf("expected the same-origin sidebar logo, got %q", meta.Logo)
	}
	replies, err := handle(pluginabi.MethodManagementRegister, nil)
	if err != nil {
		t.Fatal(err)
	}
	menus, logos := 0, 0
	for _, route := range replies.(map[string]any)["resources"].([]map[string]string) {
		if route["Menu"] != "" {
			menus++
			if route["Menu"] != "Credential Ops" || route["Path"] != "/index.html" {
				t.Fatal("only the existing workspace should appear in navigation")
			}
		}
		if "/v0/resource/plugins/credential-ops"+route["Path"] == meta.Logo {
			logos++
		}
	}
	if menus != 1 || logos != 1 {
		t.Fatalf("got %d menu entries and %d logo routes", menus, logos)
	}
	resp, err := serveStaticResource("logo.svg", pluginapi.ManagementRequest{Method: http.MethodGet})
	policy := resp.Headers.Get("Content-Security-Policy")
	if err != nil || resp.StatusCode != 200 || !strings.HasPrefix(resp.Headers.Get("Content-Type"), "image/svg+xml") ||
		!strings.HasPrefix(string(resp.Body), "<svg ") || !strings.Contains(policy, "default-src 'none'") ||
		!strings.Contains(policy, "sandbox") || strings.Contains(policy, "script-src") {
		t.Fatal("the sidebar must be able to load the embedded SVG without management access")
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		res, err := serveStaticResource("logo.svg", pluginapi.ManagementRequest{Method: method})
		if err != nil || res.StatusCode != http.StatusNotFound || len(res.Body) != 0 {
			t.Fatalf("unexpected response for %s logo.svg", method)
		}
	}
}

func TestOfficialManagementRoutesUseAuthenticatedPluginNamespace(t *testing.T) {
	reply, err := handle(pluginabi.MethodManagementRegister, nil)
	if err != nil {
		t.Fatal(err)
	}
	registration := reply.(map[string]any)
	if _, exists := registration["routes_v8"]; exists {
		t.Fatal("requires patched host route registration")
	}
	seen := map[string]bool{}
	for _, route := range registration["routes"].([]quality.ManagementRoute) {
		if !strings.HasPrefix(route.Path, "/v0/management/plugins/credential-ops/") {
			t.Fatalf("route outside plugin namespace: %s", route.Path)
		}
		key := route.Method + " " + route.Path
		if seen[key] {
			t.Fatalf("duplicate route: %s", key)
		}
		seen[key] = true
	}
	for _, required := range []string{"GET /targets", "POST /runs", "DELETE /runs/history", "GET /login/capabilities"} {
		method, path, _ := strings.Cut(required, " ")
		if !seen[method+" /v0/management/plugins/credential-ops"+path] {
			t.Fatal("missing route:", required)
		}
	}
}
