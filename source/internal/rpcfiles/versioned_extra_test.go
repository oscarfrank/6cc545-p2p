package rpcfiles

import (
	"fmt"
	"strings"
	"testing"

	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
)

func vv(name string, version uint64, writer, digestByte string) syncstate.Versioned {
	return syncstate.Versioned{
		Metadata: storage.Metadata{Name: name, Size: 3, SHA256: strings.Repeat(digestByte, 64)},
		Version:  version, WriterID: writer,
	}
}

// The wire adapter both ways: records survive a round trip, and a reply
// from a node that does not carry the new fields (version 0, empty
// writer) is refused rather than compared as a valid record.
func TestVersionedWireAdapter(t *testing.T) {
	records := []syncstate.Versioned{vv("a.txt", 4, "node-a", "1"), vv("b.txt", 9, "node-b", "2")}
	resp := FromVersioned("node-b", records)
	_, got, err := ToVersioned(resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("round trip lost records: %v", got)
	}
	for i, r := range got {
		if r != records[i] {
			t.Fatalf("round trip changed record %d: %+v want %+v", i, r, records[i])
		}
	}
	// an old-style reply: version 0 and empty writer are not valid records
	old := FromVersioned("node-b", records)
	old.Files[0].Version = 0
	old.Files[0].WriterId = ""
	if _, _, err := ToVersioned(old); err == nil {
		t.Fatal("old-style reply accepted as versioned records")
	}
	// and a bad node ID is refused
	bad := FromVersioned("bad id!", records)
	if _, _, err := ToVersioned(bad); err == nil {
		t.Fatal("bad node ID accepted")
	}
}

// The count bound: a response with more records than the catalogue
// exchange allows is refused before any validation.
func TestToVersionedCountBound(t *testing.T) {
	resp := &pb.ListFilesResponse{NodeId: "node-b"}
	for i := 0; i <= syncstate.MaxRecords; i++ {
		resp.Files = append(resp.GetFiles(), &pb.FileMetadata{
			Name: fmt.Sprintf("f%04d.txt", i), Size: 3,
			Sha256: strings.Repeat("a", 64), Version: 1, WriterId: "node-a",
		})
	}
	if _, _, err := ToVersioned(resp); err == nil {
		t.Fatal("over-count response accepted")
	}
}
