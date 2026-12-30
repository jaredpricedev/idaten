// Command fakejira behaves like Jira Data Center 9/10 for the parts Idaten uses, with seeded platform-engineering
// issues. Tokens: alice-pat (PLAT and SEC), bob-pat (PLAT), service-pat (PLAT).
//
//	go run ./test/fakejira -listen :8190 -webhook http://127.0.0.1:8080/hooks/jira?secret=dev
//
// Point Idaten at it with IDATEN_JIRA_URL=http://127.0.0.1:8190 IDATEN_JIRA_WEBHOOK_SECRET=dev
// IDATEN_JIRA_SERVICE_TOKEN=service-pat. To test failures: POST /_fake/down?on=true and POST /_fake/revoke?token=bob-pat.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"idaten/test/fakejira/jirafake"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8190", "address to serve on")
	webhook := flag.String("webhook", "", "URL to post webhooks to")
	secret := flag.String("secret", "", "sign webhooks with X-Hub-Signature using this secret")
	cloud := flag.Bool("cloud", false, "behave like Jira Cloud (Basic auth, account ids, /search/jql)")
	flag.Parse()
	s := jirafake.New()
	s.Webhook, s.Secret, s.Cloud = *webhook, *secret, *cloud
	log.Printf("fake Jira on %s, webhook %q", *listen, *webhook)
	srv := &http.Server{Addr: *listen, Handler: s, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
