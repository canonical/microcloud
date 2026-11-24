// Command microcloud-e2e-report renders a single, self-contained static
// HTML page from a Ginkgo JUnit XML report, summarizing the health of a
// MicroCloud e2e test run.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/canonical/microcloud/microcloud/test/e2e/report"
)

func main() {
	err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	in := flag.String("in", "", "Path to the Ginkgo JUnit XML report to parse")
	out := flag.String("out", "report.html", "Path to write the generated HTML report to")
	flag.Parse()

	if *in == "" {
		return errors.New("Cannot generate report: -in is required")
	}

	r, err := report.Parse(*in)
	if err != nil {
		return err
	}

	f, err := os.Create(*out)
	if err != nil {
		return fmt.Errorf("Cannot create output file: %w", err)
	}

	defer f.Close()

	err = report.Render(f, r)
	if err != nil {
		return err
	}

	fmt.Printf("Report written to %s\n", *out)

	return nil
}
