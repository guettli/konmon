// Package alertmanager sends findings to the Alertmanager v2 API, the same
// way Prometheus does: all firing alerts are re-sent on every evaluation with
// an endsAt in the near future, resolved alerts are sent with endsAt set to
// the time they were resolved.
package alertmanager

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/guettli/konmon/internal/checks"
	"github.com/guettli/konmon/internal/store"
)

// Client posts alerts to one or more Alertmanagers.
type Client struct {
	// URLs are base URLs, e.g. http://alertmanager:9093.
	URLs []string
	// Labels are added to every alert, e.g. cluster=prod.
	Labels map[string]string
	// ResolveTimeout is how long a firing alert stays firing in Alertmanager
	// if konmon stops sending it. Prometheus uses 4 evaluation intervals.
	ResolveTimeout time.Duration
	// Watchdog sends an always-firing KonmonWatchdog alert, to be routed to a
	// dead man's switch.
	Watchdog bool
	// GeneratorURL is shown as source link in Alertmanager. Optional.
	GeneratorURL string
	HTTP         *http.Client
	// Logs gives firing alerts about a container the logs annotation (the
	// container's last log lines). Optional.
	Logs LogSource
	// Docs are the annotations of the alerts of a check, by check name:
	// description (what the check reports) and runbook_url (its page).
	// Optional.
	Docs map[string]CheckDoc

	mu sync.Mutex
	// firing are the alerts of the last Notify, by labelKey.
	firing map[string]Alert
}

// LogSource returns the logs annotation of a finding's alert; ok false:
// none. It is only asked for firing alerts.
type LogSource interface {
	Logs(ctx context.Context, f *checks.Finding, now time.Time) (logs string, ok bool)
}

// CheckDoc is the documentation of a check in its alerts.
type CheckDoc struct {
	Description string
	RunbookURL  string
}

// LogsAnnotation is the annotation with the container's last log lines.
const LogsAnnotation = "logs"

// logFetchers: how many logs are fetched at the same time.
const logFetchers = 8

// Alert is the Alertmanager v2 postable alert.
type Alert struct {
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations,omitempty"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	GeneratorURL string            `json:"generatorURL,omitempty"`
}

// Notify implements monitor.Notifier.
func (c *Client) Notify(ctx context.Context, now time.Time, firing, resolved []store.FindingRow) error {
	alerts := make([]Alert, 0, len(firing)+len(resolved)+1)
	for i := range firing {
		alerts = append(alerts, c.alert(&firing[i], now, now.Add(c.ResolveTimeout)))
	}
	c.addLogs(ctx, now, firing, alerts)
	firingLabels := make(map[string]struct{}, len(alerts))
	for _, a := range alerts {
		firingLabels[labelKey(a.Labels)] = struct{}{}
	}
	sent := make(map[string]struct{}, len(alerts)+len(resolved))
	for k := range firingLabels {
		sent[k] = struct{}{}
	}
	for i := range resolved {
		a := c.alert(&resolved[i], now, resolved[i].ResolvedAt)
		// The same alert can be resolved (old object) and firing (a new
		// object with the same name, e.g. a recreated StatefulSet Pod).
		// Alertmanager would take the last one; firing must win.
		k := labelKey(a.Labels)
		if _, ok := sent[k]; ok {
			continue
		}
		sent[k] = struct{}{}
		alerts = append(alerts, a)
	}
	// An alert which fired last time and is neither firing nor resolved
	// now changed its labels (e.g. the check raised the severity of a
	// finding): resolve the old one, or it fires until its endsAt.
	c.mu.Lock()
	for k, old := range c.firing {
		if _, ok := sent[k]; !ok {
			old.EndsAt = now
			alerts = append(alerts, old)
		}
	}
	c.firing = make(map[string]Alert, len(firing))
	for _, a := range alerts[:len(firing)] {
		c.firing[labelKey(a.Labels)] = a
	}
	c.mu.Unlock()
	if c.Watchdog {
		labels := c.labels()
		labels["alertname"] = "KonmonWatchdog"
		labels["severity"] = "none"
		alerts = append(alerts, Alert{
			Labels: labels,
			Annotations: map[string]string{
				"summary": "konmon is running. This alert is always firing; route it to a dead man's switch.",
			},
			StartsAt:     now,
			EndsAt:       now.Add(c.ResolveTimeout),
			GeneratorURL: c.GeneratorURL,
		})
	}
	if len(alerts) == 0 {
		return nil
	}
	body, err := json.Marshal(alerts)
	if err != nil {
		return err
	}
	var errs []string
	for _, u := range c.URLs {
		if err := c.post(ctx, u, body); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("alertmanager: %s", strings.Join(errs, "; "))
	}
	return nil
}

// addLogs sets the logs annotation of the firing alerts, alerts[i] being
// the alert of firing[i]. The fetches run in parallel: a slow kubelet must
// not hold up the alerts for long.
func (c *Client) addLogs(ctx context.Context, now time.Time, firing []store.FindingRow, alerts []Alert) {
	if c.Logs == nil {
		return
	}
	logs := make([]string, len(firing))
	found := make([]bool, len(firing))
	sem := make(chan struct{}, logFetchers)
	var wg sync.WaitGroup
	for i := range firing {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			logs[i], found[i] = c.Logs.Logs(ctx, &firing[i].Finding, now)
		}()
	}
	wg.Wait()
	for i := range firing {
		if found[i] {
			alerts[i].Annotations[LogsAnnotation] = logs[i]
		}
	}
}

func (c *Client) labels() map[string]string {
	labels := make(map[string]string, len(c.Labels)+8)
	for k, v := range c.Labels {
		labels[k] = v
	}
	return labels
}

func (c *Client) alert(r *store.FindingRow, now, endsAt time.Time) Alert {
	f := &r.Finding
	labels := c.labels()
	labels["alertname"] = "KonmonFinding"
	labels["check"] = f.Check
	labels["severity"] = f.Severity
	setIfNotEmpty(labels, "group", f.GVR.Group)
	setIfNotEmpty(labels, "resource", f.GVR.Resource)
	setIfNotEmpty(labels, "namespace", f.Namespace)
	setIfNotEmpty(labels, "name", f.Name)
	setIfNotEmpty(labels, "condition", f.Condition)
	setIfNotEmpty(labels, "container", f.Container)
	// A check may report several findings per object; the key keeps their
	// alerts apart.
	setIfNotEmpty(labels, "key", f.Key)

	// Details become annotations (for the conditions check: status, reason
	// and the condition's message). The summary holds the whole line.
	annotations := make(map[string]string, len(f.Details)+4)
	for k, v := range f.Details {
		annotations[k] = v
	}
	annotations["summary"] = strings.TrimSpace(f.Line(now))
	// A detail of the same name wins: it is about this finding.
	doc := c.Docs[f.Check]
	if f.Check == checks.ErrorCheck {
		// The key is the check which failed: its page helps, what it
		// reports does not.
		doc = CheckDoc{RunbookURL: c.Docs[f.Key].RunbookURL}
	}
	for k, v := range map[string]string{"description": doc.Description, "runbook_url": doc.RunbookURL} {
		if _, ok := annotations[k]; !ok && v != "" {
			annotations[k] = v
		}
	}
	if !f.Since.IsZero() {
		annotations["since"] = f.Since.UTC().Format(time.RFC3339)
	}
	return Alert{
		Labels:       labels,
		Annotations:  annotations,
		StartsAt:     r.FirstSeen,
		EndsAt:       endsAt,
		GeneratorURL: c.GeneratorURL,
	}
}

func labelKey(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte(0)
		b.WriteString(labels[k])
		b.WriteByte(0)
	}
	return b.String()
}

func setIfNotEmpty(m map[string]string, k, v string) {
	if v != "" {
		m[k] = v
	}
}

func (c *Client) post(ctx context.Context, baseURL string, body []byte) error {
	u := strings.TrimSuffix(baseURL, "/") + "/api/v2/alerts"
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("post %s: %w", u, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("post %s: %s: %s", u, resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}
