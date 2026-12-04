package history

import "testing"

func TestParseConversationsOutput(t *testing.T) {
	sample := `Saved conversations: 558 (total 1.93 GB)

ID                                    SIZE      MODIFIED          STATUS  TITLE
4c8f8833-4a82-4ed1-b789-d6841aed81f9  280.0 KB  2026-08-29 13:51  idle    Install Agy Plugin Repository
feb2eb54-ab7e-422e-ae5a-aa3df6a49f0e  48.0 KB   2026-08-30 06:13  idle    (untitled)

Showing 2 of 558 conversations (use --limit 0 to show all).
`
	got := ParseConversationsOutput(sample)
	if len(got) != 2 {
		t.Fatalf("expected 2 conversations, got %d", len(got))
	}
	if got[0].ID != "4c8f8833-4a82-4ed1-b789-d6841aed81f9" {
		t.Fatalf("unexpected ID: %q", got[0].ID)
	}
	if got[0].Title != "Install Agy Plugin Repository" {
		t.Fatalf("unexpected Title: %q", got[0].Title)
	}
	if got[1].Modified != "2026-08-30 06:13" || got[1].Status != "idle" {
		t.Fatalf("unexpected row 1: %+v", got[1])
	}
}
