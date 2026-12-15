package report

import (
	"embed"
	"encoding/base64"
	"fmt"
	"html/template"
	"io"
	"strconv"
	"strings"
	"time"
)

//go:embed assets/favicon.png assets/report.css
var assetsFS embed.FS

//go:embed report.html.tmpl
var templateFS embed.FS

// templateFuncs are the helper functions made available to report.html.tmpl.
var templateFuncs = template.FuncMap{
	"formatSeconds":   formatSeconds,
	"formatTimestamp": formatTimestamp,
	"statusIcon":      statusIcon,
	"statusLabel":     statusLabel,
	"resultLabel":     resultLabel,
	"statusClass":     statusClass,
	"faviconDataURI":  faviconDataURI,
	"stylesheet":      stylesheet,
	"percent":         percent,
	"areaChip":        areaChip,
}

// stylesheet returns the embedded CSS, inlined into the page so the report
// is a single self-contained file with no external network dependency.
func stylesheet() (template.CSS, error) {
	data, err := assetsFS.ReadFile("assets/report.css")
	if err != nil {
		return "", fmt.Errorf("Cannot read embedded stylesheet: %w", err)
	}

	return template.CSS(data), nil
}

// percent formats a percentage for use as a CSS width.
func percent(p float64) string {
	return strconv.FormatFloat(p, 'f', 2, 64) + "%"
}

// areaChip returns the short status summary shown on a feature area's
// header chip, e.g. "1 failed · 2 skipped".
func areaChip(f FeatureArea) string {
	var parts []string
	if f.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", f.Failed))
	}

	if f.Skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", f.Skipped))
	}

	if f.Pending > 0 {
		parts = append(parts, fmt.Sprintf("%d pending", f.Pending))
	}

	if len(parts) == 0 {
		return "All passed"
	}

	return strings.Join(parts, " · ")
}

// statusIcon returns the Vanilla Framework icon class for a status. Icons
// are always paired with text in the template so status is never conveyed
// by color alone.
func statusIcon(s Status) string {
	switch s {
	case StatusPassed:
		return "p-icon--success"
	case StatusFailed:
		return "p-icon--error"
	case StatusPending:
		return "p-icon--warning"
	default:
		return ""
	}
}

// statusLabel returns a short, human-readable label for a status.
func statusLabel(s Status) string {
	switch s {
	case StatusPassed:
		return "Passed"
	case StatusFailed:
		return "Failed"
	case StatusPending:
		return "Pending"
	case StatusSkipped:
		return "Skipped"
	default:
		return string(s)
	}
}

// resultLabel returns the short, uppercase result label for a status,
// matching the "Result" column of the summary table.
func resultLabel(s Status) string {
	switch s {
	case StatusPassed:
		return "PASS"
	case StatusFailed:
		return "FAIL"
	case StatusPending:
		return "PENDING"
	case StatusSkipped:
		return "SKIP"
	default:
		return strings.ToUpper(string(s))
	}
}

// statusClass returns the Vanilla Framework chip class used to render a
// status badge.
func statusClass(s Status) string {
	switch s {
	case StatusPassed:
		return "p-chip--positive"
	case StatusFailed:
		return "p-chip--negative"
	case StatusPending:
		return "p-chip--caution"
	default:
		return "p-chip"
	}
}

// faviconDataURI returns the embedded MicroCloud favicon as a base64 data
// URI. The result is marked as a trusted
// template.URL since html/template's default URL sanitizer otherwise
// rejects the "data:" scheme.
func faviconDataURI() (template.URL, error) {
	data, err := assetsFS.ReadFile("assets/favicon.png")
	if err != nil {
		return "", fmt.Errorf("Cannot read embedded favicon: %w", err)
	}

	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(data)), nil
}

// junitTimestampLayout is the timestamp format emitted by the Ginkgo v2
// JUnit reporter, e.g. "2023-05-02T09:14:07". No timezone offset is
// included by Ginkgo, so the value is treated and displayed as-is, without
// any timezone conversion or labeling.
const junitTimestampLayout = "2006-01-02T15:04:05"

// displayTimestampLayout is the human-friendly format the timestamp is
// reformatted into for display, e.g. "May 2, 2023 09:14:07".
const displayTimestampLayout = "Jan 2, 2006 15:04:05"

// formatTimestamp reformats a Ginkgo JUnit timestamp for display. If it
// cannot be parsed, the original raw string is returned unchanged rather
// than failing the whole report.
func formatTimestamp(raw string) string {
	if raw == "" {
		return ""
	}

	t, err := time.Parse(junitTimestampLayout, raw)
	if err != nil {
		return raw
	}

	return t.Format(displayTimestampLayout)
}

// Render writes the HTML report for r to w.
func Render(w io.Writer, r Report) error {
	tmpl, err := template.New("report.html.tmpl").Funcs(templateFuncs).ParseFS(templateFS, "report.html.tmpl")
	if err != nil {
		return fmt.Errorf("Cannot parse report template: %w", err)
	}

	err = tmpl.Execute(w, r)
	if err != nil {
		return fmt.Errorf("Cannot render report template: %w", err)
	}

	return nil
}
