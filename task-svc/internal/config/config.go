// Package config reads settings from environment variables.
package config

import (
	"os"
	"strconv"
)

type Config struct {
	Addr         string
	DatabaseURL  string
	RedisURL     string
	OIDCIssuer   string
	OIDCJWKSURL  string
	OIDCAudience string
	S3Endpoint   string
	S3AccessKey  string
	S3SecretKey  string
	S3Bucket     string
	S3UseSSL     bool
	ReplicaName  string
	MaxUpload    int64
}

func get(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func Load() Config {
	host, _ := os.Hostname()
	issuer := get("OIDC_ISSUER", "http://localhost:8180/realms/taskapp")
	ssl, _ := strconv.ParseBool(get("S3_USE_SSL", "false"))
	return Config{
		Addr:         get("ADDR", ":8000"),
		DatabaseURL:  get("DATABASE_URL", "postgres://taskapp:taskapp@localhost:5432/taskapp?sslmode=disable"),
		RedisURL:     get("REDIS_URL", "redis://localhost:6379/0"),
		OIDCIssuer:   issuer,
		OIDCJWKSURL:  get("OIDC_JWKS_URL", issuer+"/protocol/openid-connect/certs"),
		OIDCAudience: get("OIDC_AUDIENCE", "taskapp-api"),
		S3Endpoint:   get("S3_ENDPOINT", "localhost:8333"),
		S3AccessKey:  get("S3_ACCESS_KEY", "taskapp"),
		S3SecretKey:  get("S3_SECRET_KEY", "taskapp-secret"),
		S3Bucket:     get("S3_BUCKET", "attachments"),
		S3UseSSL:     ssl,
		ReplicaName:  get("REPLICA_NAME", host),
		MaxUpload:    10 << 20,
	}
}
