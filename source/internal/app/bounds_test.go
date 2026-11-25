package app

import (
	"testing"

	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/syncstate"
)

// The synchronisation size bound restates the store's limit as a second
// number; this catches the two drifting apart.
func TestSyncSizeBoundMatchesStore(t *testing.T) {
	if syncstate.MaxRecordBytes != httpapi.MaxStoreBytes {
		t.Fatalf("syncstate.MaxRecordBytes (%d) drifted from httpapi.MaxStoreBytes (%d)",
			syncstate.MaxRecordBytes, httpapi.MaxStoreBytes)
	}
}
