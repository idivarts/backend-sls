package trendlymodels

import "testing"

func TestEditsLockedOnlyWhenOnADesktop(t *testing.T) {
	cases := []struct {
		name     string
		locality string
		want     bool
	}{
		// Every design made before design sync has no locality at all, and
		// locking those would freeze the whole library on the day this
		// shipped.
		{"a design from before sync", "", false},
		{"explicitly on the web", DesignLocalityWeb, false},
		{"checked out", DesignLocalityDesktop, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := &Design{Locality: c.locality}
			if got := d.EditsLocked(); got != c.want {
				t.Fatalf("EditsLocked() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestEditsLockedOnNilIsFalse(t *testing.T) {
	// The guard runs after a nil check in every handler, but a lock that
	// panicked on a missing design would turn "no such design" into a 500.
	var d *Design
	if d.EditsLocked() {
		t.Fatal("a design that is not there cannot be checked out")
	}
}

func TestCheckedOutLabelNamesWhoAndWhere(t *testing.T) {
	d := &Design{
		Locality:         DesignLocalityDesktop,
		CheckedOutName:   "Rahul",
		CheckedOutDevice: "Rahul's MacBook",
	}
	want := "Rahul is editing this in Trendly Studio on Rahul's MacBook"
	if got := d.CheckedOutLabel(); got != want {
		t.Fatalf("label = %q, want %q", got, want)
	}
}

func TestCheckedOutLabelWithoutANameStillReads(t *testing.T) {
	// The name is a display name and can be missing. A sentence starting
	// " is editing this" would look like a bug in the app.
	d := &Design{Locality: DesignLocalityDesktop}
	if got := d.CheckedOutLabel(); got != "Someone is editing this in Trendly Studio" {
		t.Fatalf("label = %q", got)
	}
}

func TestCheckedOutLabelIsEmptyWhenOnTheWeb(t *testing.T) {
	d := &Design{Locality: DesignLocalityWeb, CheckedOutName: "Rahul"}
	if got := d.CheckedOutLabel(); got != "" {
		t.Fatalf("label = %q, want empty", got)
	}
}

func TestBusyWithNamesWhatWouldOverwriteTheProject(t *testing.T) {
	cases := []struct {
		name string
		d    Design
		want string
	}{
		{"nothing running", Design{}, ""},
		{"finished jobs do not block", Design{
			AuthorStatus:  DesignAuthorDone,
			PreviewStatus: DesignPreviewDone,
			RenderStatus:  DesignRenderDone,
		}, ""},
		// A failed job has stopped too. Blocking on one would leave a design
		// no one could ever take, because nothing clears a failure but
		// another run.
		{"a failed render does not block", Design{RenderStatus: DesignRenderFailed}, ""},
		{"being written", Design{AuthorStatus: DesignAuthorWriting}, "being written with AI"},
		{"queued to be written", Design{AuthorStatus: DesignAuthorQueued}, "being written with AI"},
		// The one that cost a bug before: media resolution rewrites
		// index.html in the worker.
		{"being prepared", Design{PreviewStatus: DesignPreviewRunning}, "being prepared"},
		{"rendering", Design{RenderStatus: DesignRenderRendering}, "rendering"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.d.BusyWith(); got != c.want {
				t.Fatalf("BusyWith() = %q, want %q", got, c.want)
			}
		})
	}
}
