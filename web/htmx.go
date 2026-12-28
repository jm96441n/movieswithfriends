package web

import "net/http"

// WantsFragment reports whether htmx sent the request to update part of a page, so that the response must differ from the
// page a browser gets at the same URL. Call it before the response is written, because it also keeps caches from
// answering one kind of request with the response of the other, such as when the user goes back to the URL.
func WantsFragment(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Add("Vary", "HX-Request, HX-History-Restore-Request")
	return updatesPartOfPage(r)
}

// showsFlashMessages reports whether the user gets to see the flash messages of a page rendered for the request. htmx only
// takes parts of a page from the response, even of a full one, unless it restores a page or follows a boosted link.
func showsFlashMessages(r *http.Request) bool {
	return !updatesPartOfPage(r) || r.Header.Get("HX-Boosted") == "true"
}

func updatesPartOfPage(r *http.Request) bool {
	// When htmx no longer has the page that the user goes back to, it requests all of it. Only some versions of htmx send
	// HX-Request with that.
	return r.Header.Get("HX-Request") != "" && r.Header.Get("HX-History-Restore-Request") != "true"
}
