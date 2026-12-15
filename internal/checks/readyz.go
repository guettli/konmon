package checks

import "time"

// ReadyzFailure is a failing item of the API server's /readyz?verbose,
// e.g. {etcd, "reason withheld"}.
type ReadyzFailure struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

// APIServerReadyz is the readiness of the API server konmon is connected
// to: the failing items of /readyz?verbose, none if it is ready.
type APIServerReadyz struct {
	Time   time.Time       `json:"time"`
	Failed []ReadyzFailure `json:"failed"`
}

// SetAPIServerReadyz gives checks which use "apiserver-readyz" the
// readiness of the API server; nil if not known: then ctx.apiserverReadyz
// throws and the previous findings are kept.
func (s *Snapshot) SetAPIServerReadyz(r *APIServerReadyz) {
	s.apiserverReadyz = r
}
