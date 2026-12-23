package openai

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/proxyutil"
	"golang.org/x/net/proxy"
)

var errNonPublicImageAddress = errors.New("image address is not public")
var directImageTransport = &http.Transport{
	DialContext:       (&net.Dialer{Control: checkImageDestination}).DialContext,
	DisableKeepAlives: true,
}

func checkImageRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 || !validImageURL(req.URL) {
		return errors.New("invalid image redirect")
	}
	req.Header.Del("Referer")
	return nil
}

func checkImageDestination(_, address string, _ syscall.RawConn) error {
	target, err := netip.ParseAddrPort(address)
	if err != nil || !util.IsPublicProxyTarget(target.Addr().Unmap()) {
		return errNonPublicImageAddress
	}
	return nil
}

func validImageURL(u *url.URL) bool {
	if u.Hostname() == "" || u.User != nil {
		return false
	}
	port := u.Port()
	return (u.Scheme == "https" && (port == "" || port == "443")) ||
		(u.Scheme == "http" && (port == "" || port == "80"))
}

// Image URLs are upstream-controlled. Inherit only the proxy policy, never the
// generation client's credentials, request decorators or connection pool.
func newCodexImageClient(proxyURL string) *http.Client {
	return &http.Client{
		Transport: &imageDownloadTransport{
			proxyURL: proxyURL,
			lookupIP: net.DefaultResolver.LookupNetIP,
		},
		CheckRedirect: checkImageRedirect,
	}
}

type imageDownloadTransport struct {
	proxyURL string
	lookupIP func(context.Context, string, string) ([]netip.Addr, error)
}

func (t *imageDownloadTransport) proxyDialer(req *http.Request) (proxy.ContextDialer, error) {
	raw := t.proxyURL
	if raw == "" {
		// Resolve NO_PROXY and the scheme separately for every redirect.
		u, err := http.ProxyFromEnvironment(req)
		if err != nil || u == nil {
			return nil, err
		}
		raw = u.String()
	}
	dialer, mode, err := proxyutil.BuildDialer(raw)
	if err != nil || mode == proxyutil.ModeDirect {
		return nil, err
	}
	cd, ok := dialer.(proxy.ContextDialer)
	if !ok {
		return nil, errors.New("image proxy does not support context cancellation")
	}
	return cd, nil
}

func (t *imageDownloadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	dialer, err := t.proxyDialer(req)
	if err != nil {
		return nil, err
	}
	if dialer == nil {
		return directImageTransport.RoundTrip(req)
	}
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(_ context.Context, network, address string) (net.Conn, error) {
			return t.dialPublicImage(req.Context(), dialer, network, address)
		},
	}
	return transport.RoundTrip(req)
}

// A regular HTTP proxy would resolve the host again. Tunnel only to a
// validated numeric address, preserving the original Host and TLS name.
func (t *imageDownloadTransport) dialPublicImage(ctx context.Context, dialer proxy.ContextDialer, network, address string) (net.Conn, error) {
	host, port, errSplit := net.SplitHostPort(address)
	if errSplit != nil {
		return nil, errSplit
	}
	ips, errLookup := t.lookupIP(ctx, "ip", host)
	if errLookup != nil {
		return nil, errLookup
	}
	lastErr := errNonPublicImageAddress
	for _, ip := range ips {
		ip = ip.Unmap()
		if !util.IsPublicProxyTarget(ip) || ip.Zone() != "" {
			continue
		}
		conn, errDial := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if errDial == nil {
			return conn, nil
		}
		lastErr = errDial
	}
	return nil, lastErr
}
