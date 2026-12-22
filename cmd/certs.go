package cmd

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/klog/v2"

	"github.com/guettli/konmon/internal/certs"
	"github.com/guettli/konmon/internal/credentials"
)

var certsOpts struct {
	kube       kubeFlags
	namespaces []string
	output     string
	within     string
}

var certsCmd = &cobra.Command{
	Use:   "certs",
	Short: "List the certificates and tokens of the cluster, the soonest expiring first",
	Long: `List the certificates and tokens of the cluster and when they expire, the
soonest first:

  - cert-manager Certificates (status.notAfter),
  - the CA bundles of admission webhooks, APIServices and CRD conversion
    webhooks,
  - certificates and tokens in Secrets: TLS Secrets, CA bundles,
    kubeconfigs (client certificates, tokens, CAs), Argo CD clusters, JWTs
    with an expiry time. The certificate of a listed cert-manager
    Certificate is not listed again from its Secret (ca.crt is). Helm
    release and service account token Secrets are not read. Of Secrets
    only the expiry times, subjects and issuers are kept; needs list on
    secrets.
  - certificates in ConfigMaps (data and binaryData): CA bundles,
    kube-root-ca.crt, trust-manager targets. A ConfigMap copied into many
    namespaces under one name is one row (kube-system first): "(+N more)";
    in JSON, objects lists all copies as namespace/name. Needs list on
    configmaps.

Publicly trusted certificates (the roots of the Mozilla trust store and
the CAs they issue) are left out of Secrets and ConfigMaps: a trust store
would list a hundred of them. Every other certificate is listed, also an
old CA left in a bundle after a rotation, which the checks do not report:
--within may list more than the checks alert on.

With --within only those which expire within that time (or have expired)
are listed, for scripts and CI. Exit code 1: there is one; 2: there is
none, but something could not be listed; 3: konmon could not check.

Examples:
  konmon certs
  konmon certs -n my-app
  konmon certs --within 30d
  konmon certs -o json`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return listCerts(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), cmd.Flags().Changed("within"))
	},
}

func init() {
	f := certsCmd.Flags()
	certsOpts.kube.register(f)
	f.StringSliceVarP(&certsOpts.namespaces, "namespace", "n", nil,
		"Only certificates of objects in these namespaces (cluster-scoped ones like webhooks are left out). Comma-separated, glob patterns allowed.")
	f.StringVarP(&certsOpts.output, "output", "o", "table", "Output format: table or json.")
	f.StringVar(&certsOpts.within, "within", "", "Only those which expire within this time (e.g. 30d, 12h) or have expired, and exit with 1 if there is one.")
	rootCmd.AddCommand(certsCmd)
}

// certRow is one certificate or token.
type certRow struct {
	NotAfter  time.Time  `json:"notAfter"`
	NotBefore *time.Time `json:"notBefore,omitempty"`
	// Kind and Name (and Namespace) of the object which holds it.
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	// What it is in the object: "tls.crt: certificate", "CA bundle of
	// webhook x", ...
	What    string `json:"what,omitempty"`
	Subject string `json:"subject,omitempty"`
	Issuer  string `json:"issuer,omitempty"`
	IsCA    bool   `json:"isCA,omitempty"`
	// Note: why it may not be renewed (cert-manager Ready condition).
	Note string `json:"note,omitempty"`
	// Objects: all objects of Kind which hold the same certificate (CA
	// bundles), Name is the first; Whats: all places in them, as
	// "object: what".
	Objects []string `json:"objects,omitempty"`
	Whats   []string `json:"whats,omitempty"`
}

type certReport struct {
	Certificates []certRow `json:"certificates"`
	// Hidden: not within --within.
	Hidden int `json:"hidden,omitempty"`
	// Complete: every type could be listed.
	Complete bool     `json:"complete"`
	Warnings []string `json:"warnings,omitempty"`
}

var (
	certificatesGVR = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}
	caBundleGVRs    = []schema.GroupVersionResource{
		{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingwebhookconfigurations"},
		{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingwebhookconfigurations"},
		{Group: "apiregistration.k8s.io", Version: "v1", Resource: "apiservices"},
		{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"},
	}
)

// parseWithin parses "30d" or a Go duration ("12h").
func parseWithin(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(strings.TrimSpace(s), "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n >= 0 {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	}
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil || d < 0 {
		return 0, fmt.Errorf("want a number of days like 30d or a duration like 12h, got %q", s)
	}
	return d, nil
}

func listCerts(ctx context.Context, out, errOut io.Writer, gate bool) error {
	o := &certsOpts
	if o.output != "table" && o.output != "json" {
		return fmt.Errorf("--output: want table or json, got %q", o.output)
	}
	var within time.Duration
	if gate {
		d, err := parseWithin(o.within)
		if err != nil {
			return fmt.Errorf("--within: %w", err)
		}
		within = d
	}
	if _, err := globMatcher(o.namespaces); err != nil {
		return fmt.Errorf("--namespace: %w", err)
	}
	log, err := newLogger()
	if err != nil {
		return err
	}
	klog.SetSlogLogger(log)
	config, dyn, _, err := o.kube.clients()
	if err != nil {
		return err
	}
	core, err := corev1client.NewForConfig(config)
	if err != nil {
		return err
	}
	now := time.Now()
	r := certReport{Certificates: []certRow{}, Complete: true}
	warn := func(what string, err error) {
		r.Warnings = append(r.Warnings, fmt.Sprintf("cannot list %s: %v", what, err))
		r.Complete = false
	}
	show := func(ns string) bool { return len(o.namespaces) == 0 || matchGlob(ns, o.namespaces) }
	listNS := plainNamespaces(o.namespaces)
	if len(listNS) == 0 {
		listNS = []string{metav1.NamespaceAll}
	}

	// cert-manager Certificates; their Secrets are not listed again.
	managed := map[string]bool{}
	certificates, err := listAll(ctx, dyn, certificatesGVR, listNS)
	switch {
	case apierrors.IsNotFound(err):
		// cert-manager is not installed.
	case err != nil:
		warn("cert-manager Certificates, their Secrets are listed instead", err)
	}
	for i := range certificates {
		c := &certificates[i]
		if !show(c.GetNamespace()) {
			continue
		}
		row, ok := certificateRow(c)
		if !ok {
			// Not issued (or its status is lost): its Secret is listed.
			continue
		}
		r.Certificates = append(r.Certificates, row)
		if s, _, _ := unstructured.NestedString(c.Object, "spec", "secretName"); s != "" {
			managed[c.GetNamespace()+"/"+s] = true
		}
	}

	// CA bundles: cluster-scoped, not with -n.
	if len(o.namespaces) == 0 {
		var bundles []certRow
		for _, gvr := range caBundleGVRs {
			list, err := dyn.Resource(gvr).List(ctx, metav1.ListOptions{})
			if err != nil {
				if !apierrors.IsNotFound(err) {
					warn(gvr.Resource+", the CA bundles in them are missing", err)
				}
				continue
			}
			for i := range list.Items {
				bundles = append(bundles, caBundleRows(&list.Items[i])...)
			}
		}
		r.Certificates = append(r.Certificates, groupSameCert(bundles)...)
	}

	// Secrets: only expiry times, subjects and issuers are kept.
	c := &credentials.Collector{
		Client: core, Namespaces: plainNamespaces(o.namespaces),
		Skip: func(ns string) bool { return !show(ns) }, MaxAge: time.Hour,
	}
	if err := c.Update(ctx, now); err != nil {
		what := "Secrets, certificates and tokens in Secrets are missing"
		if apierrors.IsForbidden(err) {
			what = "Secrets (needs list on secrets), certificates and tokens in Secrets are missing"
		}
		warn(what, err)
	} else {
		creds, _ := c.Credentials(now)
		for k, sc := range creds {
			for _, cred := range sc.Credentials {
				// The certificate of a listed cert-manager Certificate;
				// ca.crt and other keys are listed.
				if managed[k.Namespace+"/"+k.Name] && (cred.Key == "tls.crt" || cred.Key == "tls-combined.pem") {
					continue
				}
				r.Certificates = append(r.Certificates, credentialRows(k.Namespace, k.Name, cred)...)
			}
		}
	}

	// ConfigMaps: in pages, many are large (dashboards, Helm charts).
	var cmRows []certRow
	for _, ns := range listNS {
		opts := metav1.ListOptions{Limit: 100}
		for {
			list, err := core.ConfigMaps(ns).List(ctx, opts)
			if err != nil {
				what := "ConfigMaps, the certificates in them are missing"
				if apierrors.IsForbidden(err) {
					what = "ConfigMaps (needs list on configmaps), the certificates in them are missing"
				}
				warn(what, err)
				break
			}
			for i := range list.Items {
				if show(list.Items[i].Namespace) {
					cmRows = append(cmRows, configMapRows(&list.Items[i])...)
				}
			}
			if list.Continue == "" {
				break
			}
			opts.Continue = list.Continue
		}
	}
	r.Certificates = append(r.Certificates, groupConfigMapCopies(cmRows)...)

	slices.SortFunc(r.Certificates, func(a, b certRow) int {
		return cmp.Or(a.NotAfter.Compare(b.NotAfter), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Namespace, b.Namespace),
			cmp.Compare(a.Name, b.Name), cmp.Compare(a.What, b.What), cmp.Compare(a.Subject, b.Subject))
	})
	if gate {
		r.keepWithin(now.Add(within))
	}
	if o.output == "json" {
		if err := writeJSON(out, r); err != nil {
			return err
		}
	} else {
		for _, w := range r.Warnings {
			fmt.Fprintln(errOut, "Warning:", w)
		}
		if err := printCerts(out, r, now); err != nil {
			return err
		}
	}
	switch {
	case !gate:
		return nil
	case len(r.Certificates) > 0:
		return errFindings
	case !r.Complete:
		return errIncomplete
	}
	return nil
}

// keepWithin keeps the certificates which expire before until.
func (r *certReport) keepWithin(until time.Time) {
	kept := r.Certificates[:0]
	for _, c := range r.Certificates {
		if c.NotAfter.Before(until) {
			kept = append(kept, c)
		} else {
			r.Hidden++
		}
	}
	r.Certificates = kept
}

// listAll lists a type in the namespaces ("" for all).
func listAll(ctx context.Context, dyn dynamic.Interface, gvr schema.GroupVersionResource, namespaces []string) ([]unstructured.Unstructured, error) {
	var items []unstructured.Unstructured
	for _, ns := range namespaces {
		list, err := dyn.Resource(gvr).Namespace(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return items, err
		}
		items = append(items, list.Items...)
	}
	return items, nil
}

// certificateRow is a cert-manager Certificate; ok is false before it is
// issued.
func certificateRow(c *unstructured.Unstructured) (certRow, bool) {
	str := func(path ...string) string {
		s, _, _ := unstructured.NestedString(c.Object, path...)
		return s
	}
	notAfter, err := time.Parse(time.RFC3339, str("status", "notAfter"))
	if err != nil {
		return certRow{}, false
	}
	row := certRow{NotAfter: notAfter, Kind: "Certificate", Namespace: c.GetNamespace(), Name: c.GetName()}
	if nb, err := time.Parse(time.RFC3339, str("status", "notBefore")); err == nil {
		row.NotBefore = &nb
	}
	if s := str("spec", "secretName"); s != "" {
		row.What = "Secret " + s
	}
	if cn := str("spec", "commonName"); cn != "" {
		row.Subject = "CN=" + cn
	} else if names, _, _ := unstructured.NestedStringSlice(c.Object, "spec", "dnsNames"); len(names) > 0 {
		row.Subject = strings.Join(names, ",")
	}
	if kind, name := str("spec", "issuerRef", "kind"), str("spec", "issuerRef", "name"); name != "" {
		row.Issuer = cmp.Or(kind, "Issuer") + " " + name
	}
	conds, _, _ := unstructured.NestedSlice(c.Object, "status", "conditions")
	for _, raw := range conds {
		if m, ok := raw.(map[string]any); ok && m["type"] == "Ready" && m["status"] != "True" {
			row.Note = fmt.Sprintf("Ready=%v", m["status"])
			if reason, _ := m["reason"].(string); reason != "" {
				row.Note += " " + reason
			}
		}
	}
	return row, true
}

// caBundleRows are the certificates in the CA bundles of a webhook
// configuration, APIService or CRD.
func caBundleRows(obj *unstructured.Unstructured) []certRow {
	type bundle struct{ what, data string }
	var bundles []bundle
	switch obj.GetKind() {
	case "ValidatingWebhookConfiguration", "MutatingWebhookConfiguration":
		webhooks, _, _ := unstructured.NestedSlice(obj.Object, "webhooks")
		for _, raw := range webhooks {
			w, _ := raw.(map[string]any)
			ca, _, _ := unstructured.NestedString(w, "clientConfig", "caBundle")
			name, _ := w["name"].(string)
			bundles = append(bundles, bundle{"CA bundle of webhook " + name, ca})
		}
	case "APIService":
		if skip, _, _ := unstructured.NestedBool(obj.Object, "spec", "insecureSkipTLSVerify"); !skip {
			ca, _, _ := unstructured.NestedString(obj.Object, "spec", "caBundle")
			bundles = append(bundles, bundle{"CA bundle", ca})
		}
	case "CustomResourceDefinition":
		ca, _, _ := unstructured.NestedString(obj.Object, "spec", "conversion", "webhook", "clientConfig", "caBundle")
		bundles = append(bundles, bundle{"CA bundle of the conversion webhook", ca})
	}
	var rows []certRow
	for _, b := range bundles {
		for _, c := range certs.Parse([]byte(b.data)) {
			nb := c.NotBefore
			rows = append(rows, certRow{
				NotAfter: c.NotAfter, NotBefore: &nb, Kind: obj.GetKind(), Name: obj.GetName(),
				What: b.what, Subject: c.Subject, Issuer: c.Issuer, IsCA: c.IsCA,
			})
		}
	}
	return rows
}

// groupSameCert merges the rows of the same certificate in objects of the
// same kind: a CA is often in the bundles of many webhooks or CRDs (all
// CRDs of an operator).
func groupSameCert(rows []certRow) []certRow {
	type key struct {
		kind, subject, issuer string
		notAfter              time.Time
		isCA                  bool
	}
	var out []certRow
	index := map[key]int{}
	texts := map[int][]string{} // the distinct whats of a group
	for _, row := range rows {
		k := key{row.Kind, row.Subject, row.Issuer, row.NotAfter, row.IsCA}
		where := row.Name + ": " + row.What
		i, ok := index[k]
		if !ok {
			index[k] = len(out)
			texts[len(out)] = []string{row.What}
			row.Objects, row.Whats = []string{row.Name}, []string{where}
			out = append(out, row)
			continue
		}
		g := &out[i]
		if !slices.Contains(g.Objects, row.Name) {
			g.Objects = append(g.Objects, row.Name)
		}
		if !slices.Contains(g.Whats, where) {
			g.Whats = append(g.Whats, where)
		}
		if !slices.Contains(texts[i], row.What) {
			texts[i] = append(texts[i], row.What)
		}
	}
	for i := range out {
		g := &out[i]
		slices.Sort(g.Objects)
		slices.Sort(g.Whats)
		g.Name = g.Objects[0]
		// The same place in every object (the conversion webhook of CRDs)
		// keeps its text.
		if n := len(g.Whats); n > 1 && len(texts[i]) > 1 {
			g.What = fmt.Sprintf("%d CA bundles", n)
		}
	}
	return out
}

// configMapRows are the certificates in the data and binaryData of a
// ConfigMap, without the roots of the Mozilla trust store.
func configMapRows(cm *corev1.ConfigMap) []certRow {
	var rows []certRow
	add := func(key string, data []byte) {
		for _, c := range certs.Parse(data) {
			if c.PubliclyTrusted {
				continue
			}
			nb := c.NotBefore
			rows = append(rows, certRow{
				NotAfter: c.NotAfter, NotBefore: &nb, Kind: "ConfigMap", Namespace: cm.Namespace, Name: cm.Name,
				What: key + ": certificate", Subject: c.Subject, Issuer: c.Issuer, IsCA: c.IsCA,
			})
		}
	}
	for _, key := range slices.Sorted(maps.Keys(cm.Data)) {
		if v := cm.Data[key]; strings.Contains(v, "-----BEGIN CERTIFICATE-----") {
			add(key, []byte(v))
		}
	}
	for _, key := range slices.Sorted(maps.Keys(cm.BinaryData)) {
		add(key, cm.BinaryData[key])
	}
	return rows
}

// groupConfigMapCopies merges the rows of a ConfigMap which is copied into
// many namespaces under one name (kube-root-ca.crt, trust-manager targets):
// one row, in kube-system if it is there, else in the first namespace by
// name, with all copies in Objects ("namespace/name").
func groupConfigMapCopies(rows []certRow) []certRow {
	type key struct {
		name, what, subject, issuer string
		notAfter                    time.Time
	}
	index := map[key]int{}
	var out []certRow
	for _, row := range rows {
		k := key{row.Name, row.What, row.Subject, row.Issuer, row.NotAfter}
		where := row.Namespace + "/" + row.Name
		if i, ok := index[k]; ok {
			out[i].Objects = append(out[i].Objects, where)
			continue
		}
		index[k] = len(out)
		row.Objects = []string{where}
		out = append(out, row)
	}
	for i := range out {
		g := &out[i]
		if len(g.Objects) == 1 {
			g.Objects = nil
			continue
		}
		slices.SortFunc(g.Objects, func(a, b string) int {
			ak, bk := strings.HasPrefix(a, "kube-system/"), strings.HasPrefix(b, "kube-system/")
			if ak != bk {
				if ak {
					return -1
				}
				return 1
			}
			return strings.Compare(a, b)
		})
		g.Namespace, _, _ = strings.Cut(g.Objects[0], "/")
	}
	return out
}

// credentialRows are the certificates or the token of a credential in a
// Secret.
func credentialRows(namespace, name string, cred certs.Credential) []certRow {
	what := cred.Key + ": " + cred.What
	if cred.Token != nil {
		row := certRow{
			NotAfter: cred.Token.NotAfter, Kind: "Secret", Namespace: namespace, Name: name,
			What: what, Subject: cred.Token.Subject, Issuer: cred.Token.Issuer,
		}
		if !cred.Token.IssuedAt.IsZero() {
			ia := cred.Token.IssuedAt
			row.NotBefore = &ia
		}
		return []certRow{row}
	}
	rows := make([]certRow, 0, len(cred.Certificates))
	for _, c := range cred.Certificates {
		if c.PubliclyTrusted {
			continue
		}
		nb := c.NotBefore
		rows = append(rows, certRow{
			NotAfter: c.NotAfter, NotBefore: &nb, Kind: "Secret", Namespace: namespace, Name: name,
			What: what, Subject: c.Subject, Issuer: c.Issuer, IsCA: c.IsCA,
		})
	}
	return rows
}

// left is the time until notAfter: "45d", "5h", "expired 3d ago".
func left(notAfter, now time.Time) string {
	d := notAfter.Sub(now)
	if d < 0 {
		return "expired " + roundDuration(-d) + " ago"
	}
	return roundDuration(d)
}

func printCerts(w io.Writer, r certReport, now time.Time) error {
	if len(r.Certificates) > 0 {
		t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(t, "EXPIRES\tLEFT\tNAMESPACE\tOBJECT\tWHAT\tSUBJECT")
		for _, c := range r.Certificates {
			subject := c.Subject
			if c.IsCA {
				subject += " (CA)"
			}
			if c.Note != "" {
				subject += " [" + c.Note + "]"
			}
			name := c.Name
			if n := len(c.Objects); n > 1 {
				name += fmt.Sprintf(" (+%d more)", n-1)
			}
			fmt.Fprintf(t, "%s\t%s\t%s\t%s/%s\t%s\t%s\n", c.NotAfter.UTC().Format("2006-01-02 15:04"), left(c.NotAfter, now),
				cmp.Or(c.Namespace, "-"), c.Kind, name, cmp.Or(c.What, "-"), cmp.Or(subject, "-"))
		}
		if err := t.Flush(); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(w, "No certificates.")
	}
	if r.Hidden > 0 {
		fmt.Fprintf(w, "%s which expire later not shown (--within).\n", plural(r.Hidden, "certificate"))
	}
	return nil
}
