package trendlymodels

import "testing"

func TestParseLinkDeleteAbsentKeepsTheOtherSide(t *testing.T) {
	// The whole safety property: a caller that says nothing cannot cascade.
	// Every client before this existed sent nothing.
	got, err := ParseLinkDelete("")
	if err != nil {
		t.Fatalf("absent choice errored: %v", err)
	}
	if got != LinkKeep {
		t.Fatalf("absent = %q, want %q", got, LinkKeep)
	}
	if got.DeletesTheOtherSide() {
		t.Fatal("an absent choice must never delete the other side")
	}
}

func TestParseLinkDeleteReadsBothAnswers(t *testing.T) {
	for raw, want := range map[string]LinkDelete{"keep": LinkKeep, "delete": LinkDeleteBoth} {
		got, err := ParseLinkDelete(raw)
		if err != nil {
			t.Fatalf("%q errored: %v", raw, err)
		}
		if got != want {
			t.Fatalf("%q = %q, want %q", raw, got, want)
		}
	}
	if !LinkDeleteBoth.DeletesTheOtherSide() {
		t.Fatal("delete must delete the other side")
	}
	if LinkKeep.DeletesTheOtherSide() {
		t.Fatal("keep must not delete the other side")
	}
}

func TestParseLinkDeleteRefusesAnythingElse(t *testing.T) {
	// A quiet fallback to "keep" would do the opposite of what somebody
	// clicked and report success. These are the words a client plausibly
	// sends instead.
	for _, raw := range []string{"cascade", "yes", "true", "both", "Delete", "KEEP", " keep", "unlink", "0"} {
		if _, err := ParseLinkDelete(raw); err == nil {
			t.Fatalf("%q was accepted; it must be refused", raw)
		}
	}
}
