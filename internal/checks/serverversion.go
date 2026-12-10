package checks

// SetServerVersion gives checks the version of the API server, its
// gitVersion (e.g. "v1.36.1+k3s1"); "" if it is not known: then
// ctx.serverVersion throws and the previous findings are kept.
func (s *Snapshot) SetServerVersion(v string) {
	s.serverVersion = v
}
