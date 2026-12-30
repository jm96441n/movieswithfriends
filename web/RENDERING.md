# Rendering

How handlers write pages, fragments and errors. `cmd/movieswithfriends/main.go` creates one `web.Renderer` and one `web.FlashMessager` and passes them to the `Handlers` struct of each domain. Each domain declares small `renderer` and `flashMessager` interfaces with the methods it needs. For examples, see `partymgmt/http/movies.go`.

## Renderer

- `Render(w, r, status, page, data)` writes a full page with the base layout. `page` is the path below `ui/html/pages/`, such as `"parties/show.gohtml"`. The template defines `title` and `main`.
- `RenderPartial(w, r, status, page, data)` writes a template without the base layout, for htmx. `page` is a path such as `"movies/partials/search_results.gohtml"`, or `"partials/party_list.gohtml"` for the ones in `ui/html/partials/`. Only what is outside `define` blocks is written, so a file whose content is in a `define` block must also call that block at the end.
- `ServerError(w, r, err)` logs the error and responds with a plain 500. Don't log the error in the handler too.
- `ClientError(w, r, status, message)` responds with the status and its standard text. It does not log, show or send `message`.

`Render` and `RenderPartial` call `ServerError` if the template is missing or fails.

## Template data

Each domain defines the data of its full pages in its own `http/templates.go`. The data of a full page is or embeds `web.BaseTemplateData`, which the base layout needs. Create it with `h.newBaseTemplateData(r, w, path)` before writing the response, because it can set a cookie.

## Flash messages

`h.flashMessager.SetInfoFlashMessage(w, r, msg)` and `SetErrorFlashMessage(w, r, msg)` store a message in the session cookie, so call them before writing the response. `SetFocusedErrorFlashMessage` does the same for an error that should get the focus, such as a failed login, which marks no field. The message is shown on the next full page whose `BaseTemplateData` is created, which can be in the same request. htmx requests that update part of a page leave messages for the next full page.

## htmx requests

### Redirect

Use `web.Redirect(w, r, path)` in every handler that an htmx request can reach. htmx follows an `http.Redirect` and swaps the whole target page into the current one, so `web.Redirect` tells it to navigate instead. Other requests get a normal 303 redirect. `http.Redirect` with `http.StatusSeeOther` is fine for handlers that only plain forms reach.

### WantsFragment

Use `web.WantsFragment(w, r)` when one URL serves both a page and a fragment:

```go
if web.WantsFragment(w, r) {
	h.renderer.RenderPartial(w, r, http.StatusOK, "movies/partials/search_results.gohtml", templateData)
	return
}
h.renderer.Render(w, r, http.StatusOK, "movies/index.gohtml", templateData)
```

Do not read the `HX-Request` header directly. `WantsFragment` also sets `Vary`, so that caches keep the page and the fragment apart, and returns false when htmx restores a page from the history, because htmx then needs the full page. Call it before writing the response, because it sets a header.
