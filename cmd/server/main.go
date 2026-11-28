package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/nathanamorin/local-recipes/internal/safefetch"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/ardanlabs/conf/v3"
	"github.com/labstack/echo/v4"
	"github.com/nathanamorin/local-recipes/handlers"
	"github.com/nathanamorin/local-recipes/internal/identity"
	"github.com/nathanamorin/local-recipes/internal/recipes"
	"k8s.io/klog/v2"
)

var build = "develop"

type appConfig struct {
	// Explicit env name: conf's default camelCase->SCREAMING_SNAKE_CASE
	// derivation doesn't split consecutive capitals, so "DBDSN" would
	// otherwise become LOCAL_RECIPES_DBDSN rather than the documented/
	// expected LOCAL_RECIPES_DB_DSN.
	DBDSN          string `conf:"env:DB_DSN,help:PostgreSQL connection string, e.g. postgres://user:password@host:5432/dbname?sslmode=disable (required)"`
	Addr           string `conf:"default::8080,help:listen address for the public HTTP server"`
	DBMaxOpenConns int    `conf:"default:20,help:max concurrent connections in the Postgres connection pool"`
	StaticDir      string `conf:"default:static,help:directory to serve the built frontend from"`
	UserInfoURL    string `conf:"help:OIDC userinfo endpoint used to show the signed-in user's name and picture (optional)"`
	PictureURL     string `conf:"help:profile picture URL template with {sub} replaced by the user ID, used when userinfo has none (optional)"`
	FilesDir       string `conf:"default:data/files,help:directory recipe images are stored in (the files volume in production)"`
	S3Host         string `conf:"env:S3_HOST,help:S3 endpoint host for recipe images (unset: store them in FilesDir)"`
	S3Port         string `conf:"env:S3_PORT,help:S3 endpoint port"`
	S3Bucket       string `conf:"env:S3_BUCKET,help:S3 bucket for recipe images"`
	S3AccessKey    string `conf:"env:S3_ACCESS_KEY,noprint"`
	S3SecretKey    string `conf:"env:S3_SECRET_KEY,noprint,mask"`
	S3Region       string `conf:"env:S3_REGION,default:us-east-1"`
	S3TLS          bool   `conf:"env:S3_TLS,default:false,help:use HTTPS to reach the S3 endpoint"`
}

// @title           local-recipes API
// @version         1.0
// @description     API for managing recipes, ingredient stock, ratings, and meal scheduling.
// @license.name    MIT

// @BasePath  /
func main() {
	cfg := appConfig{}
	help, err := conf.Parse("LOCAL_RECIPES", &cfg)
	if err != nil {
		if errors.Is(err, conf.ErrHelpWanted) {
			fmt.Println(help)
			os.Exit(0)
		}
		log.Fatalf("parsing config: %s", err)
	}

	if cfg.DBDSN == "" {
		log.Fatalf("LOCAL_RECIPES_DB_DSN is required (PostgreSQL connection string)")
	}

	klog.Infof("starting local-recipes build[%s] addr[%s]", build, cfg.Addr)

	db, err := recipes.InitDB(cfg.DBDSN, cfg.DBMaxOpenConns)
	if err != nil {
		klog.Fatalf("error initializing database: %s", err)
	}

	e := echo.New()

	var opts []handlers.Option
	if cfg.UserInfoURL != "" {
		opts = append(opts, handlers.WithProfiles(identity.NewProfileFetcher(cfg.UserInfoURL)))
	}
	if cfg.PictureURL != "" {
		opts = append(opts, handlers.WithPictureURLTemplate(cfg.PictureURL))
	}
	files, storeDesc, err := recipes.OpenFileStore(context.Background(), recipes.StorageConfig{
		Dir: cfg.FilesDir, S3Host: cfg.S3Host, S3Port: cfg.S3Port, S3Bucket: cfg.S3Bucket,
		S3AccessKey: cfg.S3AccessKey, S3SecretKey: cfg.S3SecretKey, S3Region: cfg.S3Region, S3TLS: cfg.S3TLS,
	})
	if err != nil {
		klog.Fatalf("opening file store: %s", err)
	}
	klog.Infof("recipe images stored in %s", storeDesc)
	fetcher := safefetch.New(recipes.MaxFileBytes)
	opts = append(opts, handlers.WithFiles(files, fetcher))

	// One-time move of legacy external image URLs into the file store.
	// Idempotent: once migrated there's nothing left to do on later boots,
	// and failures keep their URL to be retried next start.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		res, err := recipes.MigrateLegacyImages(ctx, db, files, fetcher)
		if err != nil {
			klog.Errorf("legacy image migration: %s", err)
			return
		}
		if res.Migrated > 0 || len(res.Failed) > 0 {
			klog.Infof("legacy image migration: moved %d image(s) into the file store, %d failed", res.Migrated, len(res.Failed))
		}
		for id, msg := range res.Failed {
			klog.Warningf("legacy image migration: recipe %s: %s", id, msg)
		}
	}()
	h := handlers.New(db, opts...)
	h.Register(e)

	// Unauthenticated liveness/readiness target for the k8s Deployment's
	// probes - /me (and everything else under handlers.Register) requires
	// X-Auth-Request-User and would otherwise always 401 without a
	// logged-in identity, permanently failing readiness.
	e.GET("/healthz", func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	})

	// Serve the built SPA (see static.go).
	e.GET("/*", staticHandler(cfg.StaticDir))

	if err := e.Start(cfg.Addr); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
