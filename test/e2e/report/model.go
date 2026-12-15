// Package report parses a Ginkgo JUnit XML file and renders a single
// self-contained, static HTML page summarizing the results.
package report

import (
	"regexp"
	"strings"
)

// Status represents the outcome of a single test case, mapped directly from
// the JUnit "status" attribute emitted by the Ginkgo v2 JUnit reporter.
type Status string

const (
	// StatusPassed indicates the spec passed.
	StatusPassed Status = "passed"

	// StatusFailed indicates the spec failed, timed out, was interrupted,
	// aborted, or panicked. All of these are collapsed into a single
	// failure state for reporting purposes.
	StatusFailed Status = "failed"

	// StatusPending indicates the spec was explicitly marked pending
	// (e.g. ginkgo.PIt or a Pending decorator) and was not run.
	StatusPending Status = "pending"

	// StatusSkipped indicates the spec was skipped, either explicitly via
	// ginkgo.Skip() or because an earlier spec in an ordered container
	// failed.
	StatusSkipped Status = "skipped"
)

// HookKind identifies a suite-level setup/teardown hook.
type HookKind string

const (
	// HookNone marks a regular test, not a hook.
	HookNone HookKind = ""

	// HookSetup marks a suite-level setup hook (e.g. SynchronizedBeforeSuite).
	HookSetup HookKind = "setup"

	// HookTeardown marks a suite-level teardown hook (e.g. SynchronizedAfterSuite).
	HookTeardown HookKind = "teardown"
)

// TestCase is a single test case parsed from the JUnit XML, cleaned up for
// display.
type TestCase struct {
	// Name is the human-readable, cleaned up test name with the Ginkgo
	// "[It] "/"[BeforeSuite]" style prefixes and the trailing
	// "[risk-low, builtin]" style label suffix removed, further split so
	// it no longer repeats the feature area it belongs to.
	Name string

	// FullName is the cleaned up test name (Ginkgo node-type prefix and
	// trailing label-bracket suffix removed) but without splitting off
	// the feature area, used for the "advanced details" view.
	FullName string

	// RawName is the original, unmodified JUnit test case name.
	RawName string

	// FeatureArea is the top-level Describe block this test belongs to,
	// derived from RawName.
	FeatureArea string

	// Status is the outcome of the test case.
	Status Status

	// DurationSeconds is how long the test case took to run.
	DurationSeconds float64

	// FailureMessage is a short summary of the failure, if any, with the
	// Gomega matcher boilerplate removed.
	FailureMessage string

	// SkipReason is the reason the test case was skipped, if any.
	SkipReason string

	// FullLog is the raw system-err/failure output, if any, shown behind
	// a "view full log" toggle.
	FullLog string

	// Labels are the Ginkgo labels extracted from the trailing bracket
	// suffix of RawName (e.g. "risk-low", "builtin").
	Labels []string
}

// FeatureArea groups all test cases that belong to the same top-level
// Ginkgo Describe block.
type FeatureArea struct {
	Name    string
	Tests   []TestCase
	Passed  int
	Failed  int
	Pending int
	Skipped int

	// Hook marks this "feature area" as actually being a suite-level
	// setup/teardown hook (e.g. SynchronizedBeforeSuite/AfterSuite)
	// rather than a real test scenario. Setup hooks are pinned to the
	// top and teardown hooks to the bottom of the report.
	Hook HookKind
}

// Total returns the number of test cases in this feature area.
func (f FeatureArea) Total() int {
	return len(f.Tests)
}

// Executed returns the number of test cases that were actually run, i.e.
// excluding skipped and pending ones.
func (f FeatureArea) Executed() int {
	return f.Passed + f.Failed
}

// HasFailures reports whether any test case in this feature area failed.
func (f FeatureArea) HasFailures() bool {
	return f.Failed > 0
}

// DurationSeconds returns the summed duration of all test cases in this
// feature area.
func (f FeatureArea) DurationSeconds() float64 {
	var total float64
	for _, t := range f.Tests {
		total += t.DurationSeconds
	}

	return total
}

// anchorPattern matches runs of characters not allowed in an HTML anchor.
var anchorPattern = regexp.MustCompile(`[^a-z0-9]+`)

// Anchor returns a stable HTML id for this feature area.
func (f FeatureArea) Anchor() string {
	return "area-" + strings.Trim(anchorPattern.ReplaceAllString(strings.ToLower(f.Name), "-"), "-")
}

// HookLabel returns a short tag describing the hook, or an empty string for
// regular feature areas.
func (f FeatureArea) HookLabel() string {
	switch f.Hook {
	case HookSetup:
		return "Suite setup"
	case HookTeardown:
		return "Suite teardown"
	default:
		return ""
	}
}

// Issue describes a single feature area with failures, listed in the
// verdict banner.
type Issue struct {
	Name   string
	Anchor string
	Detail string
}

// Verdict is the top-level, plain-English summary shown at the top of the
// report.
type Verdict struct {
	// Clean is true when there are no failed test cases, including suite
	// setup/teardown hooks.
	Clean bool

	// Headline is the big, scannable verdict text.
	Headline string

	// Issues lists the feature areas with failures.
	Issues []Issue
}

// StatusBreakdown holds counts of test cases grouped by status, used to
// render the summary stat cards.
type StatusBreakdown struct {
	Passed  int
	Failed  int
	Pending int
	Skipped int
}

// Total returns the sum of all status counts.
func (b StatusBreakdown) Total() int {
	return b.Passed + b.Failed + b.Pending + b.Skipped
}

// Executed returns the number of test cases that were actually run.
func (b StatusBreakdown) Executed() int {
	return b.Passed + b.Failed
}

// Report is the fully parsed and derived data model passed to the HTML
// template. All counts reflect every test case in the input XML, including
// suite setup/teardown hooks.
type Report struct {
	SuiteName       string
	Verdict         Verdict
	FeatureAreas    []FeatureArea
	Breakdown       StatusBreakdown
	DurationSeconds float64
	Timestamp       string

	// LongestArea is the feature area that took the longest to run.
	LongestArea *FeatureArea
}

// PassRate returns the percentage (0-100) of executed test cases that
// passed, or -1 if no test case was executed.
func (r Report) PassRate() int {
	executed := r.Breakdown.Executed()
	if executed == 0 {
		return -1
	}

	return r.Breakdown.Passed * 100 / executed
}

// Percent returns n as a percentage of the total number of test cases, for
// sizing the segments of the result bar.
func (r Report) Percent(n int) float64 {
	total := r.Breakdown.Total()
	if total == 0 {
		return 0
	}

	return float64(n) * 100 / float64(total)
}
