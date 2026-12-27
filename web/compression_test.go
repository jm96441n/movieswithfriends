package web_test

import (
	"compress/gzip"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jm96441n/movieswithfriends/testhelpers"
	"github.com/jm96441n/movieswithfriends/web"
)

var (
	largeHTML = "<!doctype html><p>" + strings.Repeat("hello ", 1000)
	largeCSS  = strings.Repeat("a{color:red}", 1000)
	largeFont = "wOF2" + strings.Repeat("\x00", 5000)
	// randomHTML stays larger than the server's buffers when compressed.
	randomHTML = newRandomHTML(200_000)
)

func newRandomHTML(size int) string {
	random := rand.New(rand.NewPCG(1, 2))
	text := make([]byte, size)
	for i := range text {
		text[i] = byte('a' + random.IntN(26))
	}
	return "<!doctype html><p>" + string(text)
}

type compressionRoutes struct{}

func (compressionRoutes) RegisterRoutes() []web.Route {
	write := func(contentType, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			if contentType != "" {
				w.Header().Set("Content-Type", contentType)
			}
			_, _ = io.WriteString(w, body)
		}
	}

	return []web.Route{
		{Path: "GET /page", Handler: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "HX-Request")
			w.Header().Set("HX-Trigger", "Saved")
			http.SetCookie(w, &http.Cookie{Name: "flash", Value: "1"})
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, largeHTML)
		}},
		{Path: "GET /small", Handler: write("", "<p>hi</p>")},
		{Path: "GET /list-items", Handler: write("", "<li>"+largeHTML)},
		{Path: "GET /json", Handler: write("application/json", largeHTML)},
		{Path: "GET /svg", Handler: write("image/svg+xml", largeHTML)},
		{Path: "GET /png", Handler: write("image/png", largeHTML)},
		{Path: "GET /encoded", Handler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Encoding", "br")
			_, _ = io.WriteString(w, largeHTML)
		}},
		{Path: "GET /not-modified", Handler: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotModified)
		}},
		{Path: "GET /redirect", Handler: func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/page", http.StatusSeeOther)
		}},
		{Path: "GET /panic", Handler: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, randomHTML)
			panic(http.ErrAbortHandler)
		}},
		{Path: "GET /stream", Handler: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "first")
			_ = http.NewResponseController(w).Flush()
			// Ends when the client has read the first part and hung up.
			<-r.Context().Done()
		}},
	}
}

func newCompressionServer(t *testing.T) *httptest.Server {
	t.Helper()

	assets := fstest.MapFS{
		"main.css":   {Data: []byte(largeCSS)},
		"main.js":    {Data: []byte(largeCSS)},
		"font.woff2": {Data: []byte(largeFont)},
	}
	server := httptest.NewServer(web.Routes(slog.New(slog.DiscardHandler), assets, passthroughMiddlewares{}, compressionRoutes{}))
	t.Cleanup(server.Close)
	return server
}

// send requests a path without letting the client add an Accept-Encoding header or decompress the response.
func send(t *testing.T, server *httptest.Server, method, path string, headers map[string]string) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, nil)
	testhelpers.Ok(t, err, "failed to build request")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Transport{DisableCompression: true, DisableKeepAlives: true}).RoundTrip(req)
	testhelpers.Ok(t, err, "failed to send request")
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()

	body := io.Reader(resp.Body)
	if resp.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(resp.Body)
		testhelpers.Ok(t, err, "failed to read gzip header")
		body = gz
	}
	content, err := io.ReadAll(body)
	testhelpers.Ok(t, err, "failed to read body")
	return string(content)
}

func TestRoutes_Compression(t *testing.T) {
	t.Parallel()

	const browser = "gzip, deflate, br, zstd"

	tests := map[string]struct {
		path           string
		acceptEncoding string
		wantEncoding   string
		wantBody       string
	}{
		"page":                    {"/page", browser, "gzip", largeHTML},
		"partial of list items":   {"/list-items", browser, "gzip", "<li>" + largeHTML},
		"json":                    {"/json", browser, "gzip", largeHTML},
		"svg":                     {"/svg", browser, "gzip", largeHTML},
		"stylesheet":              {"/dist/main.css", browser, "gzip", largeCSS},
		"script":                  {"/dist/main.js", browser, "gzip", largeCSS},
		"font":                    {"/dist/font.woff2", browser, "", largeFont},
		"image":                   {"/png", browser, "", largeHTML},
		"small page":              {"/small", browser, "", "<p>hi</p>"},
		"already encoded":         {"/encoded", browser, "br", largeHTML},
		"no accept-encoding":      {"/page", "", "", largeHTML},
		"gzip refused":            {"/page", "gzip;q=0, br", "", largeHTML},
		"gzip with a low quality": {"/page", "br, gzip;q=0.1", "gzip", largeHTML},
		"only other encodings":    {"/page", "br, zstd", "", largeHTML},
	}

	server := newCompressionServer(t)
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			headers := map[string]string{}
			if tc.acceptEncoding != "" {
				headers["Accept-Encoding"] = tc.acceptEncoding
			}
			resp := send(t, server, http.MethodGet, tc.path, headers)

			testhelpers.Equals(t, tc.wantEncoding, resp.Header.Get("Content-Encoding"))
			testhelpers.Equals(t, "Accept-Encoding", resp.Header.Values("Vary")[0])
			if tc.wantEncoding == "gzip" && resp.ContentLength >= int64(len(tc.wantBody)) {
				t.Errorf("expected no uncompressed Content-Length, got %d", resp.ContentLength)
			}
			testhelpers.Equals(t, tc.wantBody, readBody(t, resp))
		})
	}
}

func TestRoutes_CompressionKeepsStatusAndHeaders(t *testing.T) {
	t.Parallel()

	resp := send(t, newCompressionServer(t), http.MethodGet, "/page", map[string]string{"Accept-Encoding": "gzip"})

	testhelpers.Equals(t, http.StatusUnprocessableEntity, resp.StatusCode)
	testhelpers.Equals(t, "gzip", resp.Header.Get("Content-Encoding"))
	testhelpers.Equals(t, "text/html; charset=utf-8", resp.Header.Get("Content-Type"))
	testhelpers.Equals(t, []string{"Accept-Encoding", "HX-Request"}, resp.Header.Values("Vary"))
	testhelpers.Equals(t, "Saved", resp.Header.Get("HX-Trigger"))
	testhelpers.Equals(t, "flash=1", resp.Header.Get("Set-Cookie"))
}

func TestRoutes_CompressionWithoutBody(t *testing.T) {
	t.Parallel()

	server := newCompressionServer(t)
	for path, want := range map[string]int{"/not-modified": http.StatusNotModified, "/redirect": http.StatusSeeOther} {
		resp := send(t, server, http.MethodGet, path, map[string]string{"Accept-Encoding": "gzip"})
		testhelpers.Equals(t, want, resp.StatusCode)
		testhelpers.Equals(t, "", resp.Header.Get("Content-Encoding"))
	}
}

func TestRoutes_CompressionHead(t *testing.T) {
	t.Parallel()

	resp := send(t, newCompressionServer(t), http.MethodHead, "/dist/main.css", map[string]string{"Accept-Encoding": "gzip"})

	// HEAD describes the uncompressed asset.
	testhelpers.Equals(t, http.StatusOK, resp.StatusCode)
	testhelpers.Equals(t, "", resp.Header.Get("Content-Encoding"))
	testhelpers.Equals(t, strconv.Itoa(len(largeCSS)), resp.Header.Get("Content-Length"))
}

func TestRoutes_CompressionRange(t *testing.T) {
	t.Parallel()

	resp := send(t, newCompressionServer(t), http.MethodGet, "/dist/main.css", map[string]string{
		"Accept-Encoding": "gzip",
		"Range":           "bytes=0-1999",
	})

	testhelpers.Equals(t, http.StatusPartialContent, resp.StatusCode)
	testhelpers.Equals(t, "", resp.Header.Get("Content-Encoding"))
	testhelpers.Equals(t, largeCSS[:2000], readBody(t, resp))
}

func TestRoutes_CompressionFlush(t *testing.T) {
	t.Parallel()

	resp := send(t, newCompressionServer(t), http.MethodGet, "/stream", map[string]string{"Accept-Encoding": "gzip"})

	testhelpers.Equals(t, "gzip", resp.Header.Get("Content-Encoding"))
	gz, err := gzip.NewReader(resp.Body)
	testhelpers.Ok(t, err, "failed to read gzip header")
	got := make([]byte, len("first"))
	_, err = io.ReadFull(gz, got)
	testhelpers.Ok(t, err, "failed to read the flushed part")
	testhelpers.Equals(t, "first", string(got))
}

func TestRoutes_CompressionPadding(t *testing.T) {
	t.Parallel()

	resp := send(t, newCompressionServer(t), http.MethodGet, "/page", map[string]string{"Accept-Encoding": "gzip"})

	gz, err := gzip.NewReader(resp.Body)
	testhelpers.Ok(t, err, "failed to read gzip header")
	// gzhttp puts the padding in the comment.
	if gz.Comment == "" {
		t.Error("expected the compressed page to be padded")
	}
}

// A page cut short by a panic must not look complete, with or without compression.
func TestRoutes_CompressionPanic(t *testing.T) {
	t.Parallel()

	server := newCompressionServer(t)
	for encoding, want := range map[string]string{"identity": "", "gzip": "gzip"} {
		// The response has started by the time the handler panics.
		resp := send(t, server, http.MethodGet, "/panic", map[string]string{"Accept-Encoding": encoding})
		testhelpers.Equals(t, http.StatusOK, resp.StatusCode)
		testhelpers.Equals(t, want, resp.Header.Get("Content-Encoding"))

		if _, err := io.Copy(io.Discard, resp.Body); err == nil {
			t.Errorf("%s: expected the response to be cut off", encoding)
		}
	}
}
