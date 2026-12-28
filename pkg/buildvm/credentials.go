package buildvm

import (
	"errors"
	"net"
	"net/url"
)

// credentialAddresses are where the VM serves its service role's credentials,
// as seen on its loopback and from the build's side of the link.
func credentialAddresses(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil, errors.New("the build VM's credential address is not valid")
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return []string{net.JoinHostPort(u.Hostname(), port), net.JoinHostPort("10.99.0.1", port)}, nil
}
