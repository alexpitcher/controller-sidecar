package junostest

// writeState is the candidate configuration and the confirmed-commit state.
// The write requests are added with the connector's write path.
type writeState struct {
	active map[*conn]bool
}

func (f *Fake) write(c *conn, name string, req el) (string, bool) { return "", false }

func (f *Fake) sessionEnded(c *conn) {}
