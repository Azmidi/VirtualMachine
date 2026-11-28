// Command relay runs the Mirror relay server on a public host.
//
// Environment:
//
//	RELAY_TOKEN  required. Long random secret; agents must present it.
//	PORT         port to listen on (default 8080). Use behind an HTTPS proxy/PaaS.
//
// Or, on a plain VPS with a domain pointing at it, let the relay get its own
// Let's Encrypt certificate:  relay -domain mirror.example.com   (listens on 80 + 443)
package main

import (
	"crypto/tls"
	"embed"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"mirror/internal/relay"
)

//go:embed web
var webFS embed.FS

func main() {
	domain := flag.String("domain", "", "serve HTTPS for this domain with an automatic Let's Encrypt certificate")
	certDir := flag.String("cert-dir", "certs", "where to cache certificates (with -domain)")
	flag.Parse()

	token := os.Getenv("RELAY_TOKEN")
	if len(token) < 24 {
		log.Fatal("RELAY_TOKEN must be set to a random secret of at least 24 characters")
	}
	static, _ := fs.Sub(webFS, "web")
	h := relay.New(token, static).Handler()

	if *domain != "" {
		m := &autocert.Manager{Prompt: autocert.AcceptTOS, HostPolicy: autocert.HostWhitelist(*domain), Cache: autocert.DirCache(*certDir)}
		go func() { log.Fatal(http.ListenAndServe(":80", m.HTTPHandler(nil))) }()
		srv := &http.Server{Addr: ":443", Handler: h, TLSConfig: &tls.Config{GetCertificate: m.GetCertificate, MinVersion: tls.VersionTLS12}, ReadHeaderTimeout: 10 * time.Second}
		log.Printf("relay serving https://%s", *domain)
		log.Fatal(srv.ListenAndServeTLS("", ""))
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	srv := &http.Server{Addr: ":" + port, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("relay listening on :%s (put HTTPS in front of it)", port)
	log.Fatal(srv.ListenAndServe())
}
