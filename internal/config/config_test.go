// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"net"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Setenv("ARALDO_DATABASE_URL", "postgres://x")
	t.Setenv("ARALDO_MASTER_KEYS", "k:abc")
	t.Setenv("ARALDO_BASE_URL", "https://araldo.example/")
	t.Setenv("ARALDO_AUTO_MIGRATE", "false")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL != "https://araldo.example" || c.AutoMigrate || c.Listen != ":8080" {
		t.Fatalf("config %+v", c)
	}
}

func TestLoadReportsEveryProblem(t *testing.T) {
	t.Setenv("ARALDO_DATABASE_URL", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("ARALDO_MASTER_KEYS", "")
	t.Setenv("ARALDO_MASTER_KEYS_FILE", "")
	t.Setenv("ARALDO_BASE_URL", "not a url")
	t.Setenv("ARALDO_INSECURE_COOKIES", "maybe")
	_, err := Load()
	if err == nil {
		t.Fatal("Load succeeded")
	}
	for _, want := range []string{"ARALDO_DATABASE_URL", "ARALDO_BASE_URL", "ARALDO_INSECURE_COOKIES"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
	// One-off commands need no master keys.
	t.Setenv("ARALDO_DATABASE_URL", "postgres://x")
	t.Setenv("ARALDO_BASE_URL", "")
	t.Setenv("ARALDO_INSECURE_COOKIES", "")
	if _, err := Load(); err != nil {
		t.Fatalf("Load(): %v", err)
	}
}

// TestLoadLogLevel checks a log level that is not one is refused, rather
// than quietly logging at info. It sets the environment, so it cannot run
// in parallel, like every test here.
func TestLoadLogLevel(t *testing.T) {
	t.Setenv("ARALDO_DATABASE_URL", "postgres://x")
	t.Setenv("ARALDO_BASE_URL", "https://araldo.example")
	for _, tt := range []struct {
		level string
		ok    bool
	}{{"", true}, {"debug", true}, {"WARN", true}, {"error", true}, {"info+2", true}, {"verbose", false}, {"warning", false}} {
		t.Setenv("ARALDO_LOG_LEVEL", tt.level)
		_, err := Load()
		if tt.ok != (err == nil) || err != nil && !strings.Contains(err.Error(), "ARALDO_LOG_LEVEL") {
			t.Errorf("ARALDO_LOG_LEVEL=%q: %v", tt.level, err)
		}
	}
}

func TestLoadS3(t *testing.T) {
	t.Setenv("ARALDO_DATABASE_URL", "postgres://x")
	t.Setenv("ARALDO_BASE_URL", "https://araldo.example")
	c, err := Load()
	if err != nil || c.S3.Bucket != "" {
		t.Fatalf("without S3: %+v, %v", c.S3, err)
	}
	t.Setenv("ARALDO_S3_BUCKET", "media")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ARALDO_S3_ENDPOINT") {
		t.Fatalf("a bucket alone: %v", err)
	}
	t.Setenv("ARALDO_S3_ENDPOINT", "https://acct.r2.cloudflarestorage.com")
	t.Setenv("ARALDO_S3_ACCESS_KEY_ID", "ak")
	t.Setenv("ARALDO_S3_SECRET_ACCESS_KEY", "sk")
	c, err = Load()
	if err != nil || c.S3.Region != "auto" || c.S3.Prefix != "media/" || c.S3.Bucket != "media" {
		t.Fatalf("with S3: %+v, %v", c.S3, err)
	}
}

func TestLoadTransit(t *testing.T) {
	t.Setenv("ARALDO_DATABASE_URL", "postgres://x")
	t.Setenv("ARALDO_BASE_URL", "https://araldo.example")
	t.Setenv("ARALDO_MASTER_KEYS", "")
	t.Setenv("ARALDO_MASTER_KEYS_FILE", "")
	tests := map[string]struct {
		env  map[string]string
		want string // a substring of the error; empty for success
	}{
		"a token": {
			env: map[string]string{"ARALDO_TRANSIT_ADDR": "http://bao:8200", "ARALDO_TRANSIT_KEY": "araldo", "ARALDO_TRANSIT_TOKEN": "t"},
		},
		"a role": {
			env: map[string]string{"ARALDO_TRANSIT_ADDR": "http://bao:8200", "ARALDO_TRANSIT_KEY": "araldo", "ARALDO_TRANSIT_ROLE": "araldo"},
		},
		"no key name": {
			env:  map[string]string{"ARALDO_TRANSIT_ADDR": "http://bao:8200", "ARALDO_TRANSIT_ROLE": "araldo"},
			want: "ARALDO_TRANSIT_KEY",
		},
		"a CA over https": {
			env: map[string]string{"ARALDO_TRANSIT_ADDR": "https://bao:8200", "ARALDO_TRANSIT_KEY": "araldo", "ARALDO_TRANSIT_TOKEN": "t", "ARALDO_TRANSIT_CA": "-----BEGIN CERTIFICATE-----"},
		},
		"a CA over http": {
			env:  map[string]string{"ARALDO_TRANSIT_ADDR": "http://bao:8200", "ARALDO_TRANSIT_KEY": "araldo", "ARALDO_TRANSIT_TOKEN": "t", "ARALDO_TRANSIT_CA": "-----BEGIN CERTIFICATE-----"},
			want: "https",
		},
		"no way to log in": {
			env:  map[string]string{"ARALDO_TRANSIT_ADDR": "http://bao:8200", "ARALDO_TRANSIT_KEY": "araldo"},
			want: "ARALDO_TRANSIT_ROLE",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			for _, k := range []string{"ARALDO_TRANSIT_ADDR", "ARALDO_TRANSIT_KEY", "ARALDO_TRANSIT_TOKEN", "ARALDO_TRANSIT_TOKEN_FILE", "ARALDO_TRANSIT_ROLE", "ARALDO_TRANSIT_CA", "ARALDO_TRANSIT_CA_FILE"} {
				t.Setenv(k, tt.env[k])
			}
			c, err := Load()
			if tt.want == "" {
				if err != nil || c.Transit.Addr == "" {
					t.Fatalf("Load = %+v, %v", c.Transit, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Load error %v, want one mentioning %s", err, tt.want)
			}
		})
	}
}

// TestLoadPrivateNetworks checks that platforms and webhooks get their own
// private-network settings, so letting adapters reach a LAN Mastodon does
// not let every org's webhooks reach the LAN too.
func TestLoadPrivateNetworks(t *testing.T) {
	t.Setenv("ARALDO_DATABASE_URL", "postgres://x")
	t.Setenv("ARALDO_BASE_URL", "https://araldo.example")
	t.Setenv("ARALDO_ALLOW_PRIVATE_NETWORKS", "192.168.1.20")
	t.Setenv("ARALDO_ALLOW_PRIVATE_WEBHOOKS", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	lan := net.ParseIP("192.168.1.20")
	if !c.PrivateNetworks.Allows(lan) || c.PrivateWebhooks.Allows(lan) {
		t.Fatalf("platforms %+v, webhooks %+v", c.PrivateNetworks, c.PrivateWebhooks)
	}
	t.Setenv("ARALDO_ALLOW_PRIVATE_WEBHOOKS", "the lan")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ARALDO_ALLOW_PRIVATE_WEBHOOKS") {
		t.Fatalf("a bad setting: %v", err)
	}
}

func TestLoadSignupAndBilling(t *testing.T) {
	t.Setenv("ARALDO_DATABASE_URL", "postgres://x")
	t.Setenv("ARALDO_BASE_URL", "https://araldo.example")
	tests := []struct {
		name                 string
		signup, billing, key string
		wantErr              string
	}{
		{name: "neither"},
		{name: "both", signup: "https://araldo.example/signup", billing: "https://billing.araldo.example", key: strings.Repeat("k", 32)},
		{name: "a relative sign-up URL", signup: "/signup", wantErr: "ARALDO_SIGNUP_URL"},
		{name: "billing without a key", billing: "https://billing.araldo.example", wantErr: "ARALDO_BILLING_LINK_KEY"},
		{name: "billing with a short key", billing: "https://billing.araldo.example", key: "short", wantErr: "at least 32"},
		{name: "a billing URL that is not one", billing: "billing", key: strings.Repeat("k", 32), wantErr: "ARALDO_BILLING_URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ARALDO_SIGNUP_URL", tt.signup)
			t.Setenv("ARALDO_BILLING_URL", tt.billing)
			t.Setenv("ARALDO_BILLING_LINK_KEY", tt.key)
			c, err := Load()
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatal(err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("Load() = %v, want an error naming %s", err, tt.wantErr)
			case tt.wantErr == "" && (c.SignupURL != tt.signup || c.BillingURL != tt.billing || c.BillingLinkKey != tt.key):
				t.Fatalf("config %+v", c)
			}
		})
	}
}

// TestLoadProxySignIn checks the proxy's sign-in origins are canonical and
// anything that is not a bare https origin is refused, since it goes into
// the Content-Security-Policy. It sets the environment, so it cannot run
// in parallel.
func TestLoadProxySignIn(t *testing.T) {
	t.Setenv("ARALDO_DATABASE_URL", "postgres://x")
	t.Setenv("ARALDO_BASE_URL", "https://araldo.example")
	for _, tt := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true},
		{"https://SSO.example", "https://sso.example", true},
		{"https://sso.example/, https://login.example:8443", "https://sso.example https://login.example:8443", true},
		{"http://sso.example", "", false},
		{"https://sso.example/login", "", false},
		{"https://*.example", "", false},
		{"https://sso.example?x=1", "", false},
		{"sso.example", "", false},
	} {
		t.Setenv("ARALDO_PROXY_SIGN_IN", tt.in)
		c, err := Load()
		if (err == nil) != tt.ok {
			t.Errorf("%q: err %v, want ok %v", tt.in, err, tt.ok)
			continue
		}
		if got := strings.Join(c.ProxySignIn, " "); tt.ok && got != tt.want {
			t.Errorf("%q: got %q, want %q", tt.in, got, tt.want)
		}
	}
}
