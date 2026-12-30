package http

import (
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
)

// The errors of clientNetwork do not contain the value of the header, so that they are safe to log.
var (
	errClientIPMissing   = errors.New("the header is missing")
	errClientIPRepeated  = errors.New("the header is repeated")
	errClientIPMalformed = errors.New("the header is not an IP address")
)

// clientNetwork returns the range of addresses that counts as the client of the request, or the zero value if it is unknown.
func (h *Handlers) clientNetwork(r *http.Request, logger *slog.Logger) netip.Prefix {
	if h.ClientIPHeader == "" {
		return netip.Prefix{}
	}

	client, err := clientNetwork(r.Header, h.ClientIPHeader)
	if err != nil {
		logger.WarnContext(r.Context(), "the request is not limited per client",
			slog.String("header", h.ClientIPHeader), slog.Any("reason", err))
	}
	return client
}

// clientNetwork returns the range of addresses that counts as the client whose address is in the named header. For IPv6
// it is the /64, because a single client usually has all of its addresses.
func clientNetwork(header http.Header, name string) (netip.Prefix, error) {
	values := header.Values(name)
	switch {
	case len(values) == 0:
		return netip.Prefix{}, errClientIPMissing
	case len(values) > 1:
		return netip.Prefix{}, errClientIPRepeated
	}

	addr, err := netip.ParseAddr(values[0])
	if err != nil {
		return netip.Prefix{}, errClientIPMalformed
	}

	addr = addr.Unmap()
	bits := 64
	if addr.Is4() {
		bits = addr.BitLen()
	}
	// Prefix fails only if the address has fewer bits.
	return addr.Prefix(bits)
}
