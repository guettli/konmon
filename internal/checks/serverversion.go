package checks

// SetServerVersions gives checks which use "server-version" the versions
// (gitVersion, e.g. "v1.36.1+k3s1") of the API servers seen recently;
// none if not known: then ctx.serverVersions throws and the previous
// findings are kept.
func (s *Snapshot) SetServerVersions(versions []string) {
	s.serverVersions = versions
}
