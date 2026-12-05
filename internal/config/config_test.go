package config

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// validHash is a real bcrypt hash (of "testpass"). Load bcrypt-validates
// root_password_hash, so a stand-in string would be rejected.
const validHash = `$2a$10$XKhLm60v72htK/lAO26kDuWPXh.3DovbWhmC/tN.E1UIzH0D.moZ.`

var validKey = base64.StdEncoding.EncodeToString(make([]byte, 32))

func writeTOML(t *testing.T, content string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "ntx.toml")
	if err := os.WriteFile(f, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return f
}

// line renders one TOML key = "value" line.
func line(k, v string) string { return k + ` = "` + v + `"` + "\n" }

// base returns a valid config with every required key, minus any key named
// in omit.
func base(omit ...string) string {
	keys := [][2]string{
		{"session_secret", "supersecretkey1234567890abcdef12"},
		{"encryption_key", validKey},
		{"platform_hostname", "localhost"},
		{"root_password_hash", validHash},
	}
	var b strings.Builder
outer:
	for _, kv := range keys {
		for _, o := range omit {
			if o == kv[0] {
				continue outer
			}
		}
		b.WriteString(line(kv[0], kv[1]))
	}
	return b.String()
}

func load(t *testing.T, content string) (*Config, error) {
	t.Helper()
	return Load(writeTOML(t, content))
}

func TestLoadValidConfig(t *testing.T) {
	cfg, err := load(t, base())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 8080 || cfg.ThemesPath != "./themes" || cfg.DBDSN != "sqlite://./ntx.db" {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	if len(cfg.TrustedProxies) != 0 {
		t.Errorf("expected no trusted proxies by default, got %v", cfg.TrustedProxies)
	}
	if len(cfg.EncryptionKey) != 32 {
		t.Errorf("expected 32-byte decoded encryption key, got %d", len(cfg.EncryptionKey))
	}
}

func TestPlatformHostnameRequiredAndValidated(t *testing.T) {
	if _, err := load(t, base("platform_hostname")); err == nil {
		t.Error("missing platform_hostname: expected error")
	}
	if _, err := load(t, base("platform_hostname")+line("platform_hostname", "https://x.com")); err == nil {
		t.Error("platform_hostname with scheme: expected error")
	}
	cfg, err := load(t, base("platform_hostname")+line("platform_hostname", "Admin.Example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PlatformHostname != "admin.example.com" {
		t.Errorf("platform_hostname should be lowercased, got %q", cfg.PlatformHostname)
	}
}

func TestRootPasswordHashRequiredAndBcrypt(t *testing.T) {
	if _, err := load(t, base("root_password_hash")); err == nil {
		t.Error("missing root_password_hash: expected error")
	}
	if _, err := load(t, base("root_password_hash")+line("root_password_hash", "notahash")); err == nil {
		t.Error("malformed root_password_hash: expected error")
	}
}

func TestEncryptionKeyMustBe32Bytes(t *testing.T) {
	short := base64.StdEncoding.EncodeToString(make([]byte, 16))
	for name, content := range map[string]string{
		"missing":    base("encryption_key"),
		"not base64": base("encryption_key") + line("encryption_key", "!!!not base64!!!"),
		"16 bytes":   base("encryption_key") + line("encryption_key", short),
	} {
		if _, err := load(t, content); err == nil {
			t.Errorf("%s encryption_key: expected error", name)
		}
	}
}

func TestTrustedProxiesParsed(t *testing.T) {
	cfg, err := load(t, base()+`trusted_proxies = ["127.0.0.1/32", "::1/128"]`+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[0].String() != "127.0.0.1/32" {
		t.Errorf("unexpected trusted proxies: %v", cfg.TrustedProxies)
	}
	if _, err := load(t, base()+`trusted_proxies = ["nope"]`+"\n"); err == nil {
		t.Error("invalid CIDR: expected error")
	}
}

// An old ntx.toml must fail loudly rather than be half-applied: sites now
// live in the database.
func TestLegacyKeysRejected(t *testing.T) {
	for key, extra := range map[string]string{
		"site":                       "\n[[site]]\nkey = \"a\"\n",
		"global_admin_password_hash": line("global_admin_password_hash", "x"),
		"template_path":              line("template_path", "./t"),
		"static_path":                line("static_path", "./s"),
	} {
		// Top-level keys must precede any [[site]] table, so prepend them.
		content := extra + base()
		if key == "site" {
			content = base() + extra
		}
		_, err := load(t, content)
		if err == nil {
			t.Errorf("%s: expected error", key)
			continue
		}
		if !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "docs/usage.md") {
			t.Errorf("%s: error should name the key and point to docs/usage.md, got: %v", key, err)
		}
	}
}

func TestShortSessionSecretErrors(t *testing.T) {
	if _, err := load(t, base("session_secret")+line("session_secret", "tooshort")); err == nil {
		t.Error("short session_secret: expected error")
	}
}

func TestEnvVarOverride(t *testing.T) {
	t.Setenv("NTX_PORT", "9999")
	cfg, err := load(t, base())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 9999 {
		t.Errorf("expected NTX_PORT to override port, got %d", cfg.Port)
	}
}

func TestMediaDefaults(t *testing.T) {
	cfg, err := load(t, base())
	if err != nil {
		t.Fatal(err)
	}
	m := cfg.Media
	if m.Store != "fs" || m.Path != "./media" || m.MaxUploadBytes != 20<<20 || m.S3.Region != "auto" {
		t.Errorf("media defaults = %+v", m)
	}
}

func TestMediaStoreMustBeKnown(t *testing.T) {
	_, err := load(t, base()+line("media_store", "ftp"))
	if err == nil || !strings.Contains(err.Error(), "media_store") {
		t.Errorf("err = %v, want one naming media_store", err)
	}
}

// s3Settings are the four keys an s3 store requires.
var s3Settings = [][2]string{
	{"media_s3_endpoint", "http://localhost:9000"},
	{"media_s3_bucket", "b"},
	{"media_s3_access_key_id", "id"},
	{"media_s3_secret_access_key", "sec"},
}

// s3Config returns a valid config using the s3 store, with value in place
// of key's (and without key at all when value is "").
func s3Config(key, value string) string {
	content := base() + line("media_store", "s3")
	for _, kv := range s3Settings {
		v := kv[1]
		if kv[0] == key {
			if v = value; v == "" {
				continue
			}
		}
		content += line(kv[0], v)
	}
	return content
}

func TestMediaS3RequiresSettings(t *testing.T) {
	if _, err := load(t, s3Config("", "")); err != nil {
		t.Fatalf("complete s3 settings rejected: %v", err)
	}
	for _, kv := range s3Settings {
		_, err := load(t, s3Config(kv[0], ""))
		if err == nil || !strings.Contains(err.Error(), kv[0]) {
			t.Errorf("without %s: err = %v, want one naming it", kv[0], err)
		}
	}
}

func TestMediaS3EndpointMustBeURL(t *testing.T) {
	for _, ep := range []string{"localhost:9000", "ftp://x", "http://"} {
		_, err := load(t, s3Config("media_s3_endpoint", ep))
		if err == nil || !strings.Contains(err.Error(), "media_s3_endpoint") {
			t.Errorf("endpoint %q: err = %v, want one naming media_s3_endpoint", ep, err)
		}
	}
}

func TestMediaMaxUploadBounds(t *testing.T) {
	for _, n := range []string{"0", "101"} {
		_, err := load(t, base()+"media_max_upload_mb = "+n+"\n")
		if err == nil || !strings.Contains(err.Error(), "media_max_upload_mb") {
			t.Errorf("media_max_upload_mb = %s: err = %v, want one naming it", n, err)
		}
	}
	cfg, err := load(t, base()+"media_max_upload_mb = 100\n")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Media.MaxUploadBytes != 100<<20 {
		t.Errorf("MaxUploadBytes = %d, want %d", cfg.Media.MaxUploadBytes, 100<<20)
	}
}

func TestMediaS3FromEnv(t *testing.T) {
	t.Setenv("NTX_MEDIA_STORE", "s3")
	t.Setenv("NTX_MEDIA_S3_ENDPOINT", "http://localhost:9000")
	t.Setenv("NTX_MEDIA_S3_BUCKET", "b")
	t.Setenv("NTX_MEDIA_S3_ACCESS_KEY_ID", "id")
	t.Setenv("NTX_MEDIA_S3_SECRET_ACCESS_KEY", "sec")
	t.Setenv("NTX_MEDIA_S3_PATH_STYLE", "true")
	cfg, err := load(t, base())
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Media.S3
	if cfg.Media.Store != "s3" || s.Endpoint != "http://localhost:9000" || s.Bucket != "b" ||
		s.AccessKeyID != "id" || s.SecretAccessKey != "sec" || !s.PathStyle {
		t.Errorf("media from env = %+v", cfg.Media)
	}
}
