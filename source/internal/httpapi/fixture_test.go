package httpapi

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// TestWeek7FixtureMatchesItsClaims checks the Week 7 synthetic fixture the
// workbook asks for: a small sentence in testdata/, whose byte count and
// digest are computed by the test (a newline changes both) and verified by
// the store when the fixture is uploaded.
func TestWeek7FixtureMatchesItsClaims(t *testing.T) {
	b, err := os.ReadFile("../../testdata/week7-content.txt")
	if err != nil {
		t.Fatal(err)
	}
	h, cat, dir := newTestHandler(t, nil)
	rec := put(t, h, "week7.txt", string(b), strconv.Itoa(len(b)), shaHex(b))
	if rec.Code != http.StatusCreated {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	if len(cat.Snapshot()) != 1 || cat.Snapshot()[0].Size != int64(len(b)) {
		t.Fatalf("catalogue = %+v", cat.Snapshot())
	}
	onDisk, err := os.ReadFile(filepath.Join(dir, "week7.txt"))
	if err != nil || string(onDisk) != string(b) {
		t.Fatalf("disk = %q (%v)", onDisk, err)
	}
}
