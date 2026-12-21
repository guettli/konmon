package checks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Severities, like log levels. Findings of warning and critical are sent
// as alerts; info (best practice) never alerts and is hidden by default.
const (
	SeverityCritical = "critical"
	SeverityWarning  = "warning"
	SeverityInfo     = "info"
)

// SeverityRank orders severities: info 1, warning 2, critical 3, anything
// else 0.
func SeverityRank(s string) int {
	switch s {
	case SeverityInfo:
		return 1
	case SeverityWarning:
		return 2
	case SeverityCritical:
		return 3
	}
	return 0
}

// ParseSeverity returns the severity a flag value names: critical,
// warning or info, also crit and warn, in any case. "" if none.
func ParseSeverity(s string) string {
	switch strings.ToLower(s) {
	case SeverityCritical, "crit":
		return SeverityCritical
	case SeverityWarning, "warn":
		return SeverityWarning
	case SeverityInfo:
		return SeverityInfo
	}
	return ""
}

// Level is the label of the finding in text output: INFO, WARN or CRIT by
// its severity, UNKNOWN for a condition whose status is Unknown (whether
// the object is healthy is not known), GUESS for a condition whose type
// konmon does not know (Guessed).
func (f *Finding) Level() string {
	if f.Condition != "" && f.Details["status"] == "Unknown" {
		return "UNKNOWN"
	}
	if f.Guessed() {
		return "GUESS"
	}
	switch f.Severity {
	case SeverityCritical:
		return "CRIT"
	case SeverityWarning:
		return "WARN"
	}
	return "INFO"
}

// Guessed reports whether the finding is a condition of a type konmon
// does not know whether True or False is healthy for (the conditions
// check reports it as info with details polarity=guessed): shown, but it
// does not alert, is not escalated and does not make konmon check fail
// (unless the check is named).
func (f *Finding) Guessed() bool {
	return f.Condition != "" && f.Details["polarity"] == PolarityGuessed
}

// PolarityGuessed: details["polarity"] of a Guessed finding.
const PolarityGuessed = "guessed"

// Alerts reports whether findings of this severity are sent as alerts.
func Alerts(severity string) bool { return SeverityRank(severity) >= SeverityRank(SeverityWarning) }

// ErrorCheck is the check name of findings which report that a check failed.
const ErrorCheck = "check-error"

// Finding is one problem of one object, reported by one check.
type Finding struct {
	Check    string `json:"check"`
	Severity string `json:"severity"`

	GVR       schema.GroupVersionResource `json:"gvr"`
	Kind      string                      `json:"kind,omitempty"`
	Namespace string                      `json:"namespace,omitempty"`
	Name      string                      `json:"name"`
	UID       string                      `json:"uid"`

	// Key distinguishes several findings of one check on one object.
	Key string `json:"key,omitempty"`
	// Message is one line without an age; Line adds the age from Since.
	Message string `json:"message"`
	// Since is when the problem started, if the check knows it.
	Since     time.Time         `json:"since,omitzero"`
	Condition string            `json:"condition,omitempty"`
	Container string            `json:"container,omitempty"`
	Details   map[string]string `json:"details,omitempty"`
	// Group is a one-line title for findings of the check which belong
	// together, like the objects of one Helm release: the text output shows
	// them as one line.
	Group string `json:"group,omitempty"`
	// For overrides konmon's --for (from the check's forSeconds).
	For time.Duration `json:"for,omitempty"`
}

// ID identifies a finding across evaluations. It does not contain values
// which change while the problem persists.
func (f *Finding) ID() string {
	return f.Check + "|" + f.UID + "|" + f.Key
}

// Line formats the finding for the CLI, similar to check-conditions:
// "  namespace resource name message (age) [check]".
func (f *Finding) Line(now time.Time) string {
	return f.line(now, f.GVR.Resource)
}

// WideLine is Line with resource.group instead of the bare resource
// ("machines.cluster.x-k8s.io", as in ignore rules), for -o wide.
func (f *Finding) WideLine(now time.Time) string {
	return f.line(now, FormatResource(f.GVR.GroupResource()))
}

func (f *Finding) line(now time.Time, resource string) string {
	var b strings.Builder
	if f.UID == "" {
		b.WriteString("  " + f.Message) // not about one object, e.g. check-error
	} else {
		fmt.Fprintf(&b, "  %s %s %s %s", f.Namespace, resource, f.Name, f.Message)
	}
	if !f.Since.IsZero() {
		fmt.Fprintf(&b, " (%s)", now.Sub(f.Since).Round(time.Second))
	}
	fmt.Fprintf(&b, " [%s]", f.Check)
	return b.String()
}

// Subject is the text --ignore-finding-regex is matched against.
func (f *Finding) Subject() string {
	return fmt.Sprintf("%s %s %s/%s %s", f.Check, f.GVR.Resource, f.Namespace, f.Name, f.Message)
}

// LegacySubject is Subject with LegacyMessage, "" if there is none.
func (f *Finding) LegacySubject() string {
	m := f.LegacyMessage()
	if m == "" {
		return ""
	}
	return fmt.Sprintf("%s %s %s/%s %s", f.Check, f.GVR.Resource, f.Namespace, f.Name, m)
}

// LegacyMessage is the message of a finding of the core conditions check
// as konmon wrote it until 2026-12, with the condition message quoted:
//
//	Condition Ready=False Reason "message"
//
// since then it is 'Condition Ready=False Reason: message'. Ignore rules
// and --ignore-finding-regex written for the old message match it too. ""
// for other findings.
func (f *Finding) LegacyMessage() string {
	if f.Check != "conditions" || f.Condition == "" || f.Details == nil {
		return ""
	}
	status, ok := f.Details["status"]
	if !ok {
		return ""
	}
	m := fmt.Sprintf("Condition %s=%s %s %s", f.Condition, status, f.Details["reason"], jsonStringify(f.Details["message"]))
	if a := availableSuffix.FindStringSubmatch(f.Message); a != nil {
		m += " available " + a[1]
	}
	return m
}

// jsonStringify quotes s like JSON.stringify of goja: no HTML escapes, and
// U+2028 and U+2029 unescaped (Go's encoder always escapes them).
func jsonStringify(s string) string {
	var out strings.Builder
	out.WriteByte('"')
	start := 0
	for i, r := range s {
		if r == '\u2028' || r == '\u2029' {
			out.WriteString(jsonBody(s[start:i]))
			out.WriteRune(r)
			start = i + len(string(r))
		}
	}
	out.WriteString(jsonBody(s[start:]))
	out.WriteByte('"')
	return out.String()
}

// jsonBody is the JSON string of s without the quotes.
func jsonBody(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSuffix(b.String(), "\n"), `"`), `"`)
}

// availableSuffix is the replica count of a Deployment without minimum
// availability, which the old message had without parentheses.
var availableSuffix = regexp.MustCompile(` \(available (\d+/\d+)\)$`)
