package main

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// checkProduction is the inverse of checkControllerBoundary for mode: production:
// the inform URL must be a private IP address, so a typo or a copied public URL
// can never inform some other host. When controller.production_hosts is set it
// must also list that address.
func checkProduction(informURL string, production []string) error {
	u, err := url.Parse(informURL)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("controller URL is not usable")
	}
	host := strings.ToLower(u.Hostname())
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("mode production needs the controller as an IP address, got %q", host)
	}
	if !ip.IsPrivate() && !ip.IsLoopback() {
		return fmt.Errorf("mode production only informs a private address; %s is public", host)
	}
	if len(production) == 0 {
		return nil
	}
	for _, p := range production {
		if strings.ToLower(strings.TrimSpace(p)) == host {
			return nil
		}
	}
	return fmt.Errorf("%s is not in controller.production_hosts (that list names the controller(s) this service may inform in production)", host)
}
