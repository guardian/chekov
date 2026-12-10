package nginx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProxyPreservesAuthorityOnlyForChekovBackend(t *testing.T) {
	generator := NewConfigGenerator("", "", "")
	config := generator.renderConfig(nil)
	for _, line := range []string{"map $http_host $chekov_request_authority {", "default $http_host;", `"" $host;`} {
		if !strings.Contains(config, line) {
			t.Errorf("missing authority mapping: %s", line)
		}
	}
	ui := Route{Hostname: "ui-alias.local.dev", TargetHost: "127.0.0.1", TargetPort: 18080}
	app := Route{Hostname: "app.local.dev", TargetHost: "app", TargetPort: 18080, Protocol: "https"}
	uiConfig := strings.Join(generator.generateServerBlock(ui), "\n")
	appConfig := strings.Join(generator.generateServerBlock(app), "\n")
	if strings.Contains(uiConfig, "proxy_set_header Host $host;") {
		t.Fatal("UI alias should preserve the authority on HTTP and HTTPS")
	}
	if strings.Count(appConfig, "proxy_set_header Host $host;") != 2 || !strings.Contains(appConfig, "proxy_ssl_name $host;") {
		t.Fatal("service Host and TLS server name should remain hostname-only")
	}
}

func TestWildcardRouteConfig(t *testing.T) {
	generator := NewConfigGenerator("", "/default.crt", "/default.key")
	config := strings.Join(generator.generateServerBlock(Route{Hostname: "*.s3.app.local.dev", TargetHost: "app", TargetPort: 8080}), "\n")
	for _, want := range []string{
		"upstream upstream_wildcard_s3_app_local_dev {",
		"proxy_pass http://upstream_wildcard_s3_app_local_dev;",
		"server_name *.s3.app.local.dev;",
	} {
		if !strings.Contains(config, want) {
			t.Errorf("wildcard config missing %q:\n%s", want, config)
		}
	}
}

func TestRoutingErrorLifecycle(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = \"$NGINX_TEST_FAILURE\" ]; then\n echo 'simulated nginx error' >&2\n exit 1\nfi\n"
	if err := os.WriteFile(filepath.Join(dir, "nginx"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	generator := NewConfigGenerator(filepath.Join(dir, "generated.conf"), "", "")
	t.Setenv("NGINX_TEST_FAILURE", "-t")
	if generator.ValidateConfig() || !strings.Contains(generator.RoutingError(), "simulated nginx error") {
		t.Fatal("validation failure not exposed")
	}
	t.Setenv("NGINX_TEST_FAILURE", "-s")
	if !generator.ValidateConfig() || generator.RoutingError() == "" {
		t.Fatal("validation alone cleared the activation error")
	}
	if generator.ReloadNginx() || !strings.Contains(generator.RoutingError(), "Failed to reload") {
		t.Fatal("reload failure not exposed")
	}
	t.Setenv("NGINX_TEST_FAILURE", "")
	if !generator.ReloadNginx() || generator.RoutingError() != "" {
		t.Fatal("successful reload did not clear the error")
	}
}

func TestRoutingWriteFailure(t *testing.T) {
	generator := NewConfigGenerator(filepath.Join(t.TempDir(), "missing", "generated.conf"), "", "")
	if err := generator.ApplyRoutes(nil); err == nil || !strings.Contains(generator.RoutingError(), "Failed to write") {
		t.Fatal("write failure not exposed")
	}
}

func TestApplyRoutesIfChangedSkipsLoadedConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nginx"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	generator := NewConfigGenerator(filepath.Join(dir, "generated.conf"), "", "")
	first := []Route{{Hostname: "app.local.dev", TargetHost: "app", TargetPort: 8080}}
	second := []Route{{Hostname: "app.local.dev", TargetHost: "app", TargetPort: 9090}}

	if changed, err := generator.ApplyRoutesIfChanged(first); err != nil || !changed {
		t.Fatalf("first apply: changed=%t err=%v", changed, err)
	}
	if changed, _ := generator.ApplyRoutesIfChanged(first); !changed {
		t.Fatal("config not yet loaded by nginx must still be reported as changed")
	}
	if !generator.ReloadNginx() {
		t.Fatal("reload failed")
	}
	if changed, err := generator.ApplyRoutesIfChanged(first); err != nil || changed {
		t.Fatalf("unchanged apply: changed=%t err=%v", changed, err)
	}
	if changed, err := generator.ApplyRoutesIfChanged(second); err != nil || !changed {
		t.Fatalf("changed apply: changed=%t err=%v", changed, err)
	}
	if routes := generator.CurrentRoutes(); routes[0].TargetPort != 9090 {
		t.Fatalf("routes not updated: %+v", routes)
	}
}

func TestSSMTunnelForwardsRemoteHost(t *testing.T) {
	generator := NewConfigGenerator("", "", "")
	route := Route{
		Hostname:   "router.local.dev-gutools.co.uk",
		TargetHost: "127.0.0.1",
		TargetPort: 40000,
		Protocol:   "https",
		VerifySSL:  true,
		VerifyName: "router-v2-code.gu-web.net",
	}
	config := strings.Join(generator.generateServerBlock(route), "\n")
	if strings.Count(config, "proxy_set_header Host router-v2-code.gu-web.net;") != 2 {
		t.Fatalf("tunnel route should forward the remote ALB host, got:\n%s", config)
	}
	if !strings.Contains(config, "proxy_ssl_name router-v2-code.gu-web.net;") {
		t.Fatalf("tunnel route should verify the remote ALB TLS name, got:\n%s", config)
	}
}
