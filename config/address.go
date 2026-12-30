package config

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

var errNotHTTPS = errors.New("the address must begin with https://: anyone on the way can change what an http:// " +
	"address answers, and what it answers runs with administrator rights")

// checkAddress lets through https:// addresses, and http:// ones of this machine, which the tests use.
func checkAddress(address string) error {
	parsed, err := url.Parse(address)
	if err != nil {
		return err
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		return nil
	case "http":
		if isThisMachine(parsed.Hostname()) {
			return nil
		}
		return errNotHTTPS
	}
	return fmt.Errorf("%q is not a web address", address)
}

func isThisMachine(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkRedirect keeps a redirect from leaving https://, which would undo the check of the address that was asked for.
func checkRedirect(request *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(request.URL.Scheme, "https") {
		return fmt.Errorf("the server sent go-sing on to %s://%s: %w", request.URL.Scheme, request.URL.Host, errNotHTTPS)
	}
	return checkAddress(request.URL.String())
}
