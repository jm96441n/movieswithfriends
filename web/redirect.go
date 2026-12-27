package web

import "net/http"

// Redirect sends the browser to another page of the app. htmx would follow a normal redirect and swap that page into the
// current one, so it is told to navigate instead. When it restores a page from the history it does follow the redirect,
// because it then replaces the whole page and ignores HX-Redirect.
func Redirect(w http.ResponseWriter, r *http.Request, path string) {
	if WantsFragment(w, r) {
		w.Header().Set("HX-Redirect", path)
		return
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}
