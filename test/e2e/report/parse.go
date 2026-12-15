package report

import (
	"encoding/xml"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// junitTestSuites mirrors the top-level <testsuites> element emitted by the
// Ginkgo v2 JUnit reporter.
type junitTestSuites struct {
	XMLName xml.Name         `xml:"testsuites"`
	Suites  []junitTestSuite `xml:"testsuite"`
}

type junitTestSuite struct {
	Name      string          `xml:"name,attr"`
	Timestamp string          `xml:"timestamp,attr"`
	Time      float64         `xml:"time,attr"`
	Cases     []junitTestCase `xml:"testcase"`
}

type junitTestCase struct {
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	Status    string        `xml:"status,attr"`
	Time      float64       `xml:"time,attr"`
	Failure   *junitFailure `xml:"failure"`
	Error     *junitFailure `xml:"error"`
	Skipped   *junitSkipped `xml:"skipped"`
	SystemErr string        `xml:"system-err"`
}

type junitFailure struct {
	Message     string `xml:"message,attr"`
	Description string `xml:",chardata"`
}

type junitSkipped struct {
	Message string `xml:"message,attr"`
}

// prefixPattern matches the leading Ginkgo node-type marker, e.g.
// "[It] ", "[BeforeSuite] ", "[SynchronizedBeforeSuite]".
var prefixPattern = regexp.MustCompile(`^\[[^\]]+\]\s*`)

// labelSuffixPattern matches the trailing Ginkgo label group, e.g.
// " [risk-low, builtin]" at the end of a test case name.
var labelSuffixPattern = regexp.MustCompile(`\s*\[([^\[\]]+)\]\s*$`)

// splitPattern finds the first occurrence of " when " or " that ", which by
// convention in this codebase separates the Describe/Context portion of a
// spec's full text from its When/It portion.
var splitPattern = regexp.MustCompile(` (when|that) `)

// lifecyclePattern matches a Describe block name ending in "lifecycle",
// e.g. "Storage lifecycle", used to trim an over-long Describe+Context
// prefix down to just the Describe portion.
var lifecyclePattern = regexp.MustCompile(`(?i)^(.*?\blifecycle\b)`)

// Parse reads a Ginkgo JUnit XML file from path and builds a Report.
func Parse(path string) (Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Report{}, fmt.Errorf("Cannot read JUnit XML file: %w", err)
	}

	var suites junitTestSuites
	err = xml.Unmarshal(data, &suites)
	if err != nil {
		return Report{}, fmt.Errorf("Cannot parse JUnit XML file: %w", err)
	}

	areas := map[string]*FeatureArea{}
	var areaOrder []string

	report := Report{}

	for _, suite := range suites.Suites {
		if suite.Timestamp != "" {
			report.Timestamp = suite.Timestamp
		}

		if suite.Name != "" {
			report.SuiteName = suite.Name
		}

		report.DurationSeconds += suite.Time

		for _, c := range suite.Cases {
			tc, hook := parseTestCase(c)

			area, ok := areas[tc.FeatureArea]
			if !ok {
				area = &FeatureArea{Name: tc.FeatureArea, Hook: hook}
				areas[tc.FeatureArea] = area
				areaOrder = append(areaOrder, tc.FeatureArea)
			}

			area.Tests = append(area.Tests, tc)

			switch tc.Status {
			case StatusPassed:
				area.Passed++
				report.Breakdown.Passed++
			case StatusFailed:
				area.Failed++
				report.Breakdown.Failed++
			case StatusPending:
				area.Pending++
				report.Breakdown.Pending++
			case StatusSkipped:
				area.Skipped++
				report.Breakdown.Skipped++
			}
		}
	}

	sort.Strings(areaOrder)

	// Order: setup hooks, regular areas with failures, remaining regular
	// areas, teardown hooks. Each group is sorted alphabetically.
	var setup, failing, passing, teardown []FeatureArea

	for _, name := range areaOrder {
		area := *areas[name]

		switch {
		case area.Hook == HookSetup:
			setup = append(setup, area)
		case area.Hook == HookTeardown:
			teardown = append(teardown, area)
		case area.HasFailures():
			failing = append(failing, area)
		default:
			passing = append(passing, area)
		}
	}

	for _, group := range [][]FeatureArea{setup, failing, passing, teardown} {
		report.FeatureAreas = append(report.FeatureAreas, group...)
	}

	for i := range report.FeatureAreas {
		area := &report.FeatureAreas[i]
		if report.LongestArea == nil || area.DurationSeconds() > report.LongestArea.DurationSeconds() {
			report.LongestArea = area
		}
	}

	report.Verdict = buildVerdict(report.FeatureAreas)

	return report, nil
}

// plural returns "<n> <singular>" or "<n> <plural>" depending on n.
func plural(n int, singular string, pluralForm string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}

	return fmt.Sprintf("%d %s", n, pluralForm)
}

// buildVerdict constructs the top-level verdict shown at the top of the
// report, listing every feature area (including hooks) with failures.
func buildVerdict(areas []FeatureArea) Verdict {
	var issues []Issue

	for _, area := range areas {
		if !area.HasFailures() {
			continue
		}

		detail := area.Failed
		parts := []string{fmt.Sprintf("%d failed", detail)}
		if area.Skipped > 0 {
			parts = append(parts, fmt.Sprintf("%d skipped", area.Skipped))
		}

		issues = append(issues, Issue{
			Name:   area.Name,
			Anchor: area.Anchor(),
			Detail: strings.Join(parts, ", "),
		})
	}

	if len(issues) == 0 {
		return Verdict{Clean: true, Headline: "No issues found"}
	}

	return Verdict{
		Clean:    false,
		Headline: plural(len(issues), "issue needs", "issues need") + " attention",
		Issues:   issues,
	}
}

// parseTestCase converts a raw JUnit testcase into the cleaned up TestCase
// model, deriving its feature area, display name, status, and labels. The
// second return value reports whether this test case is a suite-level
// setup/teardown hook rather than a regular test.
func parseTestCase(c junitTestCase) (TestCase, HookKind) {
	status := parseStatus(c.Status)

	hookName := strings.Trim(prefixPattern.FindString(c.Name), "[] ")
	rest := prefixPattern.ReplaceAllString(c.Name, "")

	name, labels := stripLabelSuffix(rest)
	name = strings.TrimSpace(name)

	area, display := deriveFeatureAreaAndName(name)
	fullName := name
	hook := HookNone

	// For suite-level hooks (e.g. "[SynchronizedBeforeSuite]") there is
	// no spec text left after stripping the node-type prefix: treat the
	// hook itself as its own feature area, pinned to the top/bottom of
	// the report rather than grouped with regular tests.
	if name == "" && hookName != "" {
		area = hookName
		display = hookName
		fullName = hookName
		hook = HookSetup
		if strings.Contains(hookName, "After") {
			hook = HookTeardown
		}
	}

	tc := TestCase{
		Name:            display,
		FullName:        fullName,
		RawName:         c.Name,
		FeatureArea:     area,
		Status:          status,
		DurationSeconds: c.Time,
		Labels:          labels,
		FullLog:         strings.TrimSpace(c.SystemErr),
	}

	failure := c.Failure
	if failure == nil {
		failure = c.Error
	}

	switch {
	case failure != nil:
		tc.FailureMessage = summarizeFailure(failure.Message)
		if tc.FullLog == "" {
			tc.FullLog = strings.TrimSpace(failure.Description)
		}

	case c.Skipped != nil:
		tc.SkipReason = strings.TrimPrefix(firstLine(c.Skipped.Message), "skipped - ")
	}

	return tc, hook
}

// gomegaNoisePattern matches lines of a Gomega failure message that carry
// no useful information for a reader: the matcher heading (e.g.
// "Unexpected error:") and the Go type/pointer line (e.g.
// "<*fmt.wrapError | 0x22e6d011f340>:").
var gomegaNoisePattern = regexp.MustCompile(`^(\[FAILED\]\s*)?(Unexpected error:|Expected success, but got an error:|<[^>]+>:?)$`)

// maxFailureSummary is the maximum length, in runes, of a failure summary.
const maxFailureSummary = 300

// summarizeFailure extracts the meaningful part of a Gomega failure
// message, skipping the matcher heading and Go type lines, and truncates it
// to a readable length. A line ending with ":" is joined with the lines
// following it (e.g. a list of per-member errors), up to the first Go value
// dump ("{").
func summarizeFailure(msg string) string {
	var parts []string
	for _, line := range strings.Split(msg, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || (len(parts) == 0 && gomegaNoisePattern.MatchString(line)) {
			continue
		}

		if strings.HasPrefix(line, "{") || strings.HasPrefix(line, "In [") {
			break
		}

		parts = append(parts, line)
		if !strings.HasSuffix(line, ":") {
			break
		}
	}

	summary := strings.Join(parts, " ")
	if summary == "" {
		summary = firstLine(msg)
	}

	runes := []rune(summary)
	if len(runes) > maxFailureSummary {
		summary = strings.TrimSpace(string(runes[:maxFailureSummary])) + "…"
	}

	return summary
}

// parseStatus maps the raw JUnit status attribute to a Status. Any failure
// variant (failed, timedout, interrupted, aborted, panicked) is collapsed
// into StatusFailed.
func parseStatus(raw string) Status {
	switch raw {
	case "passed":
		return StatusPassed
	case "pending":
		return StatusPending
	case "skipped":
		return StatusSkipped
	default:
		return StatusFailed
	}
}

// stripLabelSuffix removes the trailing "[label, label]" bracket group from
// a test case name, if present, and returns the cleaned name plus the
// extracted labels.
func stripLabelSuffix(name string) (string, []string) {
	match := labelSuffixPattern.FindStringSubmatch(name)
	if match == nil {
		return name, nil
	}

	cleaned := labelSuffixPattern.ReplaceAllString(name, "")

	var labels []string
	for _, l := range strings.Split(match[1], ",") {
		l = strings.TrimSpace(l)
		if l != "" {
			labels = append(labels, l)
		}
	}

	return cleaned, labels
}

// deriveFeatureAreaAndName approximates the originating Describe block
// (feature area) and the leaf-level test description from the full,
// flattened Ginkgo spec text. This is a best-effort heuristic based on this
// codebase's naming conventions (Describe blocks named "X lifecycle", or a
// single word such as "Connectivity"), since the JUnit format does not
// preserve the Describe/Context/When/It hierarchy separately.
func deriveFeatureAreaAndName(cleaned string) (area string, display string) {
	if cleaned == "" {
		return "", ""
	}

	// The Describe/Context portion is, at most, everything up to the
	// first "when"/"that" split (if any); otherwise it may span the
	// entire string (e.g. specs with no Context/When nesting).
	candidate := cleaned
	loc := splitPattern.FindStringIndex(cleaned)
	if loc != nil {
		candidate = cleaned[:loc[0]]
	}

	candidate = strings.TrimSpace(candidate)

	// Prefer the "X lifecycle" convention used by this codebase's
	// Describe blocks, wherever it appears in the candidate, so that
	// specs without a "when"/"that" clause (e.g. direct It()s under a
	// Describe) still group correctly.
	m := lifecyclePattern.FindStringSubmatch(candidate)
	if m != nil {
		area = strings.TrimSpace(m[1])
		display = strings.TrimSpace(strings.TrimPrefix(cleaned, m[1]))

		if display == "" {
			display = cleaned
		}

		return area, display
	}

	if loc != nil {
		return candidate, strings.TrimSpace(cleaned[loc[0]:])
	}

	// No "when"/"that" split and no recognizable "lifecycle" Describe
	// name found: treat the whole string as both the feature area and
	// the display name (e.g. single-word Describe blocks like
	// "Connectivity").
	return cleaned, cleaned
}

// firstLine returns the first non-empty line of s.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}

	return ""
}

// formatSeconds formats a duration in seconds as a human-friendly string,
// e.g. "125.4" -> "2m 5s". Exported for use by the template via a FuncMap.
func formatSeconds(seconds float64) string {
	total := int(seconds)
	hours := total / 3600
	minutes := (total % 3600) / 60
	secs := total % 60

	switch {
	case hours > 0:
		return strconv.Itoa(hours) + "h " + strconv.Itoa(minutes) + "m " + strconv.Itoa(secs) + "s"
	case minutes > 0:
		return strconv.Itoa(minutes) + "m " + strconv.Itoa(secs) + "s"
	default:
		return strconv.Itoa(secs) + "s"
	}
}
