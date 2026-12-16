package fleet

import (
	"os"
	"testing"

	"github.com/sturlabragason/fleet/internal/mail"
)

// Fleet's own notices land in the admiral's inbox without a wake line
// (ADR-344 c): the admiral reads them with its next tool reply.
func TestNoticesDoNotWakeTheAdmiral(t *testing.T) {
	f := &Fleet{Home: t.TempDir()}
	f.tellAdmiralBox(mail.Admiral, "killed 2 leftover process(es) of a1")
	if err := f.NoticeToAdmiral(mail.Admiral, followName, "3 follow-ups"); err != nil {
		t.Fatal(err)
	}
	if got := f.Mail().Peek(mail.Admiral); len(got) != 2 {
		t.Fatalf("inbox: %+v", got)
	}
	if _, err := os.Stat(f.wakePath(mail.Admiral)); err == nil {
		t.Error("a notice queued a wake line")
	}
}
