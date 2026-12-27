package web

import (
	"fmt"
	"net/http"

	"github.com/klauspost/compress/gzhttp"
)

// compressedContentTypes leaves out fonts and images, because their formats are already compressed.
var compressedContentTypes = []string{
	"text/html",
	"text/css",
	"text/javascript",
	"application/javascript",
	"application/json",
	"image/svg+xml",
	// The type that net/http detects for partials that start with a tag it does not know, such as <li>.
	"text/plain",
}

// maxCompressionPadding is the most bytes of padding added to a compressed response.
const maxCompressionPadding = 32

var gzipWrapper = newGzipWrapper()

// newGzipWrapper panics if the options are invalid, because they are fixed.
func newGzipWrapper() func(http.Handler) http.HandlerFunc {
	wrapper, err := gzhttp.NewWrapper(
		gzhttp.EnableZstd(false),
		gzhttp.ContentTypes(compressedContentTypes),
		// The movie search shows both the query and the user's email address, so the compressed size hints at whether
		// they match (BREACH). The padding hides small differences in size. It is derived with SHA-256, because
		// whoever chooses the query can work out padding that is derived with the default CRC.
		gzhttp.RandomJitter(maxCompressionPadding, 0, true),
	)
	if err != nil {
		panic(fmt.Sprintf("invalid compression options: %v", err))
	}
	return wrapper
}

// compress gzips responses for clients that accept it. Small responses, partial content and responses that already have
// an encoding are sent as they are. Assets are compressed again for every request, which is cheap enough because browsers
// keep them. ETags are not changed, so a handler that sets one must make it differ between encodings.
func compress(next http.Handler) http.Handler {
	return gzipWrapper(next)
}
