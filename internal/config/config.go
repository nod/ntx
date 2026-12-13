// Package config loads ntx's server settings. Sites, sections and people
// live in the database and are managed in the browser; this file only holds
// what the process needs to start.
package config

import (
	"encoding/base64"
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	"github.com/spf13/viper"
	"golang.org/x/crypto/bcrypt"

	"github.com/nod/ntx/internal/media"
	"github.com/nod/ntx/internal/validate"
)

type Config struct {
	BindAddr         string
	Port             int
	DBDSN            string
	Dev              bool
	TrustedProxies   []netip.Prefix
	SessionSecret    string
	EncryptionKey    []byte // decoded; exactly 32 bytes
	ThemesPath       string
	PlatformHostname string // lowercased
	RootPasswordHash string
	Media            MediaConfig
}

// MediaConfig says where uploaded images are stored.
type MediaConfig struct {
	Store          string // "fs" or "s3"
	Path           string // fs: the storage folder
	MaxUploadBytes int64  // media_max_upload_mb << 20
	S3             media.S3Config
}

// raw mirrors the TOML shape before parsing and validation.
type raw struct {
	BindAddr         string   `mapstructure:"bind_addr"`
	Port             int      `mapstructure:"port"`
	DBDSN            string   `mapstructure:"db_dsn"`
	Dev              bool     `mapstructure:"dev"`
	TrustedProxies   []string `mapstructure:"trusted_proxies"`
	SessionSecret    string   `mapstructure:"session_secret"`
	EncryptionKey    string   `mapstructure:"encryption_key"`
	ThemesPath       string   `mapstructure:"themes_path"`
	PlatformHostname string   `mapstructure:"platform_hostname"`
	RootPasswordHash string   `mapstructure:"root_password_hash"`

	MediaStore             string `mapstructure:"media_store"`
	MediaPath              string `mapstructure:"media_path"`
	MediaMaxUploadMB       int    `mapstructure:"media_max_upload_mb"`
	MediaS3Endpoint        string `mapstructure:"media_s3_endpoint"`
	MediaS3Region          string `mapstructure:"media_s3_region"`
	MediaS3Bucket          string `mapstructure:"media_s3_bucket"`
	MediaS3Prefix          string `mapstructure:"media_s3_prefix"`
	MediaS3AccessKeyID     string `mapstructure:"media_s3_access_key_id"`
	MediaS3SecretAccessKey string `mapstructure:"media_s3_secret_access_key"`
	MediaS3PathStyle       bool   `mapstructure:"media_s3_path_style"`
}

// legacyKeys are settings from the config-file era of sites. A config that
// still has them predates web-managed sites, and is rejected rather than
// half-applied.
var legacyKeys = []string{"site", "global_admin_password_hash", "template_path", "static_path"}

func Load(cfgFile string) (*Config, error) {
	v := viper.New()

	v.SetDefault("db_dsn", "sqlite://./ntx.db")
	v.SetDefault("port", 8080)
	v.SetDefault("themes_path", "./themes")
	v.SetDefault("dev", false)
	// Every media key needs a default: AutomaticEnv only reaches keys viper
	// already knows about.
	v.SetDefault("media_store", "fs")
	v.SetDefault("media_path", "./media")
	v.SetDefault("media_max_upload_mb", 20)
	v.SetDefault("media_s3_endpoint", "")
	v.SetDefault("media_s3_region", "auto")
	v.SetDefault("media_s3_bucket", "")
	v.SetDefault("media_s3_prefix", "")
	v.SetDefault("media_s3_access_key_id", "")
	v.SetDefault("media_s3_secret_access_key", "")
	v.SetDefault("media_s3_path_style", false)

	v.SetEnvPrefix("NTX")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if cfgFile != "" {
		v.SetConfigFile(cfgFile)
	} else {
		v.SetConfigName("ntx")
		v.SetConfigType("toml")
		v.AddConfigPath(".")
	}

	if err := v.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return nil, fmt.Errorf("reading config: %w", err)
		}
	}

	for _, k := range legacyKeys {
		if v.InConfig(k) {
			return nil, fmt.Errorf("config key %q is no longer supported: sites are now created and managed in the browser by root (see docs/usage.md)", k)
		}
	}

	var r raw
	if err := v.Unmarshal(&r); err != nil {
		return nil, fmt.Errorf("unmarshaling config: %w", err)
	}

	if len(r.SessionSecret) < 32 {
		return nil, fmt.Errorf("session_secret must be set, at least 32 characters (run: ntx gen-config)")
	}

	if r.EncryptionKey == "" {
		return nil, fmt.Errorf("encryption_key must be set: 32 random bytes, base64 (run: ntx gen-config)")
	}
	key, err := base64.StdEncoding.DecodeString(r.EncryptionKey)
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("encryption_key must be 32 bytes, base64-encoded")
	}

	host := strings.ToLower(r.PlatformHostname)
	if host == "" {
		return nil, fmt.Errorf("platform_hostname must be set: the hostname root signs in on before any site exists")
	}
	if err := validate.Hostname(host); err != nil {
		return nil, fmt.Errorf("platform_hostname: %w", err)
	}

	if r.RootPasswordHash == "" {
		return nil, fmt.Errorf("root_password_hash must be set (run: ntx hash-password)")
	}
	if err := checkBcryptHash(r.RootPasswordHash); err != nil {
		return nil, fmt.Errorf("root_password_hash: %w", err)
	}

	proxies := make([]netip.Prefix, 0, len(r.TrustedProxies))
	for _, p := range r.TrustedProxies {
		pfx, err := netip.ParsePrefix(strings.TrimSpace(p))
		if err != nil {
			return nil, fmt.Errorf("trusted_proxies: %q is not a CIDR (e.g. \"127.0.0.1/32\"): %w", p, err)
		}
		proxies = append(proxies, pfx)
	}

	mc, err := mediaConfig(r)
	if err != nil {
		return nil, err
	}

	return &Config{
		BindAddr:         r.BindAddr,
		Port:             r.Port,
		DBDSN:            r.DBDSN,
		Dev:              r.Dev,
		TrustedProxies:   proxies,
		SessionSecret:    r.SessionSecret,
		EncryptionKey:    key,
		ThemesPath:       r.ThemesPath,
		PlatformHostname: host,
		RootPasswordHash: r.RootPasswordHash,
		Media:            mc,
	}, nil
}

func mediaConfig(r raw) (MediaConfig, error) {
	mc := MediaConfig{
		Store:          r.MediaStore,
		Path:           r.MediaPath,
		MaxUploadBytes: int64(r.MediaMaxUploadMB) << 20,
		S3: media.S3Config{
			Endpoint:        r.MediaS3Endpoint,
			Region:          r.MediaS3Region,
			Bucket:          r.MediaS3Bucket,
			Prefix:          r.MediaS3Prefix,
			AccessKeyID:     r.MediaS3AccessKeyID,
			SecretAccessKey: r.MediaS3SecretAccessKey,
			PathStyle:       r.MediaS3PathStyle,
		},
	}
	if r.MediaMaxUploadMB < 1 || r.MediaMaxUploadMB > 100 {
		return mc, fmt.Errorf("media_max_upload_mb must be between 1 and 100, got %d", r.MediaMaxUploadMB)
	}
	switch mc.Store {
	case "fs":
		if mc.Path == "" {
			return mc, fmt.Errorf("media_path must be set when media_store is \"fs\"")
		}
	case "s3":
		required := []struct{ key, value string }{
			{"media_s3_endpoint", mc.S3.Endpoint},
			{"media_s3_bucket", mc.S3.Bucket},
			{"media_s3_access_key_id", mc.S3.AccessKeyID},
			{"media_s3_secret_access_key", mc.S3.SecretAccessKey},
		}
		for _, f := range required {
			if f.value == "" {
				return mc, fmt.Errorf("%s must be set when media_store is \"s3\"", f.key)
			}
		}
		u, err := url.Parse(mc.S3.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") {
			return mc, fmt.Errorf("media_s3_endpoint %q must be an http:// or https:// URL with no path (e.g. \"https://<account>.r2.cloudflarestorage.com\")", mc.S3.Endpoint)
		}
	default:
		return mc, fmt.Errorf("media_store must be \"fs\" or \"s3\", got %q", mc.Store)
	}
	return mc, nil
}

// checkBcryptHash rejects anything that is not a well-formed bcrypt hash.
// A truncated or mis-pasted hash is otherwise invisible until someone tries
// to log in, at which point every attempt fails with "Invalid password".
func checkBcryptHash(hash string) error {
	if _, err := bcrypt.Cost([]byte(hash)); err != nil {
		return fmt.Errorf("not a valid bcrypt hash (run: ntx hash-password): %w", err)
	}
	return nil
}
