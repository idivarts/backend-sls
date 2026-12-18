// Command studio_oauth_dev serves the Trendly Studio OAuth endpoints on
// localhost, so the sign-in flow can be exercised with a real browser.
//
// The flow cannot be checked any other way: it is three redirects between a
// browser, this server and a loopback listener in the desktop app, and the
// interesting failures (a provider popup, an unauthorised domain, a redirect
// that does not come back) only appear when a browser is actually driving it.
// The lambda entry point calls lambda.Start and so cannot serve HTTP here.
//
// It also gives the one environment where Firebase's social sign-in works
// without configuration: localhost is an authorised domain in every Firebase
// project by default, while a new backend host is not until someone adds it.
//
//	FIREBASE_CONFIG_PATH=../backend-sls/service-account.json \
//	FIREBASE_WEB_API_KEY=... \
//	go run ./cmd/studio_oauth_dev
//
// Localhost only, on purpose — see bindAddr below.
package main

import (
	"log"
	"os"

	apihandler "github.com/idivarts/backend-sls/pkg/api_handler"

	"github.com/idivarts/backend-sls/internal/trendlyapis/studio_oauth"
)

// bindAddr is hardcoded to the loopback interface rather than taken from a
// flag. This server has no authentication in front of it and mints Firebase
// sessions; binding it to 0.0.0.0 on a laptop on a café network would hand
// that out to the network. A developer who truly needs otherwise can edit it
// and see this comment while doing so.
const bindAddr = "127.0.0.1:8099"

func main() {
	if os.Getenv("FIREBASE_WEB_API_KEY") == "" {
		log.Println("⚠️  FIREBASE_WEB_API_KEY is unset: /oauth/authorize will answer 503, by design")
	}

	oauth := apihandler.GinEngine.Group("/oauth")
	oauth.GET("/authorize", studio_oauth.Authorize)
	oauth.POST("/complete", studio_oauth.Complete)
	oauth.POST("/token", studio_oauth.Token)
	oauth.POST("/revoke", studio_oauth.Revoke)
	oauth.POST("/device/code", studio_oauth.DeviceAuthorization)
	oauth.GET("/device", studio_oauth.DeviceVerify)
	oauth.GET("/device/done", studio_oauth.DeviceDone)

	log.Printf("studio oauth dev server on http://%s", bindAddr)
	if err := apihandler.GinEngine.Run(bindAddr); err != nil {
		log.Fatal(err)
	}
}
