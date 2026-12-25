package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	fb "github.com/idivarts/backend-sls/pkg/firebase"
)

// Mints an ID token for the signed-in manager so the new routes can be
// exercised exactly as the desktop app will. Read-only; throwaway.
func main() {
	auth, err := fb.FirebaseApp.Auth(context.Background())
	if err != nil {
		panic(err)
	}
	custom, err := auth.CustomToken(context.Background(), os.Getenv("MGR_UID"))
	if err != nil {
		panic(err)
	}
	body, _ := json.Marshal(map[string]any{"token": custom, "returnSecureToken": true})
	res, err := http.Post(
		"https://identitytoolkit.googleapis.com/v1/accounts:signInWithCustomToken?key="+os.Getenv("WEB_API_KEY"),
		"application/json", strings.NewReader(string(body)))
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var out struct {
		IDToken string `json:"idToken"`
	}
	json.Unmarshal(b, &out)
	if out.IDToken == "" {
		panic("no token: " + string(b))
	}
	fmt.Print(out.IDToken)
}
