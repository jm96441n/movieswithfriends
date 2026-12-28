package partymgmt

import (
	"context"
	"net/http"
)

// SetTransport replaces the network, so that tests can run in a synctest bubble.
func (t *TMDBClient) SetTransport(transport http.RoundTripper) {
	t.client.HTTPClient = &http.Client{Transport: transport}
}

// LoadGenres repeats the genre request that NewTMDBClient makes, which has no way to replace the network first.
func (t *TMDBClient) LoadGenres(ctx context.Context) error {
	return t.fillCache(ctx)
}
