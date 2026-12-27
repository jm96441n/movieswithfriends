package web

import "net/http"

// Redirect sends the browser to another page of the app. htmx would follow a normal redirect and swap that page into the
// current one, so it is told to navigate instead.
func Redirect(w http.ResponseWriter, r *http.Request, path string) {
	// Keeps caches from answering a normal request with the empty response meant for htmx, or the other way around.
	w.Header().Add("Vary", "HX-Request")

	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", path)
		return
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}
