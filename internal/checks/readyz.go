package checks

import "time"

// ReadyzFailure is a failing item of the API server's /readyz?verbose,
// e.g. {etcd, "reason withheld"}.
type ReadyzFailure struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

// APIServerReadyz is the readiness of the API servers: several reads of
// /readyz?verbose (behind a load balancer each may reach another API
// server). Reads: the reads which were answered; FailedReads: those which
// said not ready; Failed: the failing items of all of them, by name.
type APIServerReadyz struct {
	Time        time.Time       `json:"time"`
	Reads       int             `json:"reads"`
	FailedReads int             `json:"failedReads"`
	Failed      []ReadyzFailure `json:"failed"`
}

// SetAPIServerReadyz gives checks which use "apiserver-readyz" the
// readiness of the API servers; nil if not known: then
// ctx.apiserverReadyz throws and the previous findings are kept.
func (s *Snapshot) SetAPIServerReadyz(r *APIServerReadyz) {
	s.apiserverReadyz = r
}
