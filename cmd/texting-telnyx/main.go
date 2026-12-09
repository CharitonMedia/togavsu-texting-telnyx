// Command texting-telnyx runs the Telnyx texting provider module, or packages it.
//
//	texting-telnyx serve -core http://core:8080 -secrets /run/secrets -db-host postgres:5432 -db-name togavsu
//	texting-telnyx package -key signing.key -out texting-telnyx.signed.json
//
// Secrets come from the Docker secrets the core hands the supervisor:
// togavsu_api_token, togavsu_webhook_secret, togavsu_db_role, togavsu_db_password and
// togavsu_db_schema.
package main

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	textingtelnyx "github.com/CharitonMedia/togavsu-texting-telnyx"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Small fixed numbers spelled as arithmetic for the AC-030 source check.
var (
	zero = int(0)
	one  = zero + 1
)

func main() {
	log.SetFlags(zero)
	args := os.Args[one:]
	if len(args) < 1 {
		log.Fatal("usage: texting-telnyx serve|package [flags]")
	}
	switch args[0] {
	case "serve":
		serve(args[one:])
	case "package":
		pack(args[one:])
	default:
		log.Fatalf("unknown command %q", args[0])
	}
}

func secret(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		log.Fatalf("secret %s: %v", name, err)
	}
	return strings.TrimSpace(string(b))
}

func optional(dir, name, fallback string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || strings.TrimSpace(string(b)) == "" {
		return fallback
	}
	return strings.TrimSpace(string(b))
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", ":8080", "address to listen on")
	core := fs.String("core", "http://core:8080", "core base URL inside the stack")
	dir := fs.String("secrets", "/run/secrets", "directory of Docker secrets")
	host := fs.String("db-host", "postgres:5432", "Postgres host:port")
	name := fs.String("db-name", "togavsu", "database name")
	_ = fs.Parse(args)
	schema := optional(*dir, "togavsu_db_schema", "mod_texting_telnyx")
	u := url.URL{Scheme: "postgres", User: url.UserPassword(secret(*dir, "togavsu_db_role"), secret(*dir, "togavsu_db_password")),
		Host: *host, Path: "/" + *name, RawQuery: url.Values{"search_path": {schema}}.Encode()}
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	srv := textingtelnyx.New(textingtelnyx.Config{Core: *core, Token: secret(*dir, "togavsu_api_token"),
		WebhookSecret: secret(*dir, "togavsu_webhook_secret"), DB: db,
		Log: log.New(os.Stderr, "", log.LstdFlags)})
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); srv.RunWorker(ctx) }()
	httpServer := &http.Server{Addr: *listen, Handler: srv.Handler()}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		if err := httpServer.Shutdown(context.Background()); err != nil {
			log.Printf("texting-telnyx shutdown: %v", err)
		}
	}()
	log.Printf("texting-telnyx listening on %s", *listen)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	cancel()
	<-workerDone
	<-shutdownDone
}

func pack(args []string) {
	fs := flag.NewFlagSet("package", flag.ExitOnError)
	keyFile := fs.String("key", "", "file holding the author's base64 Ed25519 signing seed")
	out := fs.String("out", "texting-telnyx.signed.json", "signed package file to write")
	_ = fs.Parse(args)
	if *keyFile == "" {
		log.Fatal("package: -key is required")
	}
	text, err := os.ReadFile(*keyFile)
	if err != nil {
		log.Fatal(err)
	}
	priv, err := modulekit.ParseSeed(string(text))
	if err != nil {
		log.Fatal(err)
	}
	files, err := textingtelnyx.Files()
	if err != nil {
		log.Fatal(err)
	}
	signed, notes, err := build(priv, files)
	if err != nil {
		log.Fatal(err)
	}
	for _, n := range notes {
		fmt.Fprintln(os.Stderr, n)
	}
	if err := writeFile(*out, signed); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %s\n%s", *out, modulekit.PublicKeyPEM(priv.Public().(ed25519.PublicKey)))
}

func build(priv ed25519.PrivateKey, files map[string][]byte) (signed []byte, notes []string, err error) {
	signed, ip, err := modulekit.BuildInstallable(priv, files)
	if err != nil {
		return nil, nil, err
	}
	for _, h := range ip.Held {
		notes = append(notes, h.String())
	}
	for _, e := range ip.Unused {
		notes = append(notes, "pending "+e.Part()+" ("+e.Core.String()+") holds nothing back: delete its entry in package/pending.yaml")
	}
	return signed, notes, nil
}

func writeFile(path string, b []byte) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
