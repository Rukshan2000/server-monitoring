package api

import (
	_ "embed"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

//go:embed install.sh
var installScript string

// installRoutes serves the installer, the agent downloads and the web UI. All are public.
func (a *API) installRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]string{"public_url": a.PublicURL})
	})
	mux.HandleFunc("GET /install.sh", func(w http.ResponseWriter, r *http.Request) {
		key, err := os.ReadFile(filepath.Join(a.AgentDir, "release.pub"))
		if err != nil || a.PublicURL == "" {
			fail(w, http.StatusServiceUnavailable, "installer is not configured: set PUBLIC_URL and AGENT_DIR with a signed release")
			return
		}
		w.Header().Set("Content-Type", "text/x-shellscript")
		w.Write([]byte(strings.NewReplacer("@@SERVER@@", a.PublicURL, "@@PUBKEY@@", strings.TrimSpace(string(key))).Replace(installScript)))
	})
	// The same script, fixed to uninstall. It needs no release or configuration.
	mux.HandleFunc("GET /uninstall.sh", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/x-shellscript")
		w.Write([]byte(strings.NewReplacer("@@SERVER@@", a.PublicURL, "@@PUBKEY@@", "",
			`main "$@"`, "main --uninstall").Replace(installScript)))
	})
	for _, name := range []string{"agent-linux-amd64", "agent-linux-arm64"} {
		for _, file := range []string{name, name + ".sig"} {
			mux.HandleFunc("GET /download/"+file, func(w http.ResponseWriter, r *http.Request) {
				http.ServeFile(w, r, filepath.Join(a.AgentDir, file))
			})
		}
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { fail(w, http.StatusNotFound, "not found") })
	if a.UI != nil {
		if _, err := fs.Stat(a.UI, "index.html"); err == nil {
			mux.Handle("/", http.FileServerFS(a.UI))
		}
	}
}
