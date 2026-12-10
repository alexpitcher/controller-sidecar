package main

import (
	"flag"
	"fmt"
	"net/http"
	"time"
)

// healthcheckMain asks the running service's /healthz and exits non-zero unless
// it answers 200. It exists for container images that have no curl or shell
// (Docker HEALTHCHECK / compose healthcheck). Loopback only, read-only.
func healthcheckMain(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	addr := fs.String("addr", defaultMetricsAddr(), "the service's -metrics-addr (default: "+envMetricsAddr+", else 127.0.0.1:9109)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + *addr + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned HTTP %d", resp.StatusCode)
	}
	return nil
}
