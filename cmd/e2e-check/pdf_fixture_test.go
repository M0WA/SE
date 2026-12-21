package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The fixture's page must be wider than its text, otherwise extractors that
// crop to the page drop the tail of the marker.
func TestBuildMinimalPDF_PageGrowsWithTheText(t *testing.T) {
	short := string(buildMinimalPDF("a"))
	long := string(buildMinimalPDF(strings.Repeat("W", 200)))
	widthOf := func(pdf string) (w int) {
		i := strings.Index(pdf, "/MediaBox [0 0 ")
		if i < 0 {
			t.Fatalf("no MediaBox in %q", pdf)
		}
		if _, err := fmt.Sscanf(pdf[i:], "/MediaBox [0 0 %d", &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	if widthOf(long) <= widthOf(short) {
		t.Errorf("page width must grow with the text: short=%d long=%d", widthOf(short), widthOf(long))
	}
	if widthOf(long) < 200*9 {
		t.Errorf("page of %d pt cannot hold 200 characters of 18 pt text", widthOf(long))
	}
}

// With poppler installed, the whole marker must survive a page-cropping
// extractor (the regression this fixture had: "...7c1e9" came out as "...7c1").
func TestBuildMinimalPDF_MarkerSurvivesPageCroppingExtraction(t *testing.T) {
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		t.Skip("pdftotext not installed")
	}
	const marker = "PDFMARKER7c1e9"
	path := filepath.Join(t.TempDir(), "f.pdf")
	if err := os.WriteFile(path, buildMinimalPDF("The secret code is "+marker), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := exec.Command(bin, path, "-")
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), marker) {
		t.Errorf("pdftotext lost part of the marker: %q", out.String())
	}
}
