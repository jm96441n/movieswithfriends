package partymgmt

import "net/http"

// SetTransport replaces the network, so that tests can run in a synctest bubble.
func (t *TMDBClient) SetTransport(transport http.RoundTripper) {
	t.client.HTTPClient = &http.Client{Transport: transport}
}
